package analytics

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const (
	analyticsInstanceFetchConcurrency = 8
	analyticsSegmentFetchConcurrency  = 8
)

var (
	analyticsInstanceFetchMaxInFlight atomic.Int32
	fetchAnalyticsReportInstancesFn   = fetchAnalyticsReportInstances
)

func collectAnalyticsReports(ctx context.Context, d *shared.Deps, client *asc.Client, reports []asc.Resource[asc.AnalyticsReportAttributes], instanceOpts []asc.AnalyticsReportInstancesOption, includeSegments bool, processingDateFilter string) ([]asc.AnalyticsReportGetReport, int, error) {
	results := make([]asc.AnalyticsReportGetReport, len(reports))
	include := make([]bool, len(reports))
	counts := make([]int, len(reports))
	sem := make(chan struct{}, analyticsInstanceFetchConcurrency)
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var firstErr error
	var firstErrOnce sync.Once
	recordError := func(err error) {
		if err == nil {
			return
		}
		firstErrOnce.Do(func() {
			firstErr = err
			cancel()
		})
	}
	reportWorkers := max(1, min(len(reports), analyticsInstanceFetchConcurrency))
	segmentWorkers := max(1, analyticsSegmentFetchConcurrency/reportWorkers)
	var wg sync.WaitGroup
	var inFlight atomic.Int32
	for index, report := range reports {
		wg.Add(1)
		go func(index int, report asc.Resource[asc.AnalyticsReportAttributes]) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-workCtx.Done():
				return
			}
			current := inFlight.Add(1)
			for {
				seen := analyticsInstanceFetchMaxInFlight.Load()
				if current <= seen || analyticsInstanceFetchMaxInFlight.CompareAndSwap(seen, current) {
					break
				}
			}
			defer func() {
				inFlight.Add(-1)
				<-sem
			}()
			reportResult, count, err := analyticsReportResultWithConcurrency(workCtx, d, client, report, instanceOpts, includeSegments, segmentWorkers)
			if err != nil {
				recordError(err)
				return
			}
			results[index] = reportResult
			counts[index] = count
			include[index] = processingDateFilter == "" || count != 0
		}(index, report)
	}
	wg.Wait()
	if firstErr != nil {
		return nil, 0, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	collected := make([]asc.AnalyticsReportGetReport, 0, len(reports))
	total := 0
	for index := range reports {
		total += counts[index]
		if include[index] {
			collected = append(collected, results[index])
		}
	}
	return collected, total, nil
}

func analyticsReportResultWithConcurrency(ctx context.Context, d *shared.Deps, client *asc.Client, report asc.Resource[asc.AnalyticsReportAttributes], instanceOpts []asc.AnalyticsReportInstancesOption, includeSegments bool, segmentConcurrency int) (asc.AnalyticsReportGetReport, int, error) {
	instances, err := fetchAnalyticsReportInstancesFn(ctx, d, client, report.ID, instanceOpts...)
	if err != nil {
		return asc.AnalyticsReportGetReport{}, 0, fmt.Errorf("analytics view: failed to fetch instances: %w", err)
	}
	result, err := analyticsReportResultFromInstancesWithConcurrency(ctx, d, client, report, instances, includeSegments, segmentConcurrency)
	if err != nil {
		return asc.AnalyticsReportGetReport{}, 0, err
	}
	return result, len(instances), nil
}

func analyticsReportResultFromInstances(ctx context.Context, d *shared.Deps, client *asc.Client, report asc.Resource[asc.AnalyticsReportAttributes], instances []asc.Resource[asc.AnalyticsReportInstanceAttributes], includeSegments bool) (asc.AnalyticsReportGetReport, error) {
	return analyticsReportResultFromInstancesWithConcurrency(ctx, d, client, report, instances, includeSegments, analyticsSegmentFetchConcurrency)
}

func analyticsReportResultFromInstancesWithConcurrency(ctx context.Context, d *shared.Deps, client *asc.Client, report asc.Resource[asc.AnalyticsReportAttributes], instances []asc.Resource[asc.AnalyticsReportInstanceAttributes], includeSegments bool, segmentConcurrency int) (asc.AnalyticsReportGetReport, error) {
	reportResult := asc.AnalyticsReportGetReport{
		ID:          report.ID,
		ReportType:  report.Attributes.ReportType,
		Name:        report.Attributes.Name,
		Category:    report.Attributes.Category,
		Granularity: report.Attributes.Granularity,
	}
	if len(instances) == 0 {
		return reportResult, nil
	}

	reportResult.Instances = make([]asc.AnalyticsReportGetInstance, len(instances))
	for index, instance := range instances {
		reportResult.Instances[index] = asc.AnalyticsReportGetInstance{
			ID:             instance.ID,
			ReportDate:     instance.Attributes.ReportDate,
			ProcessingDate: instance.Attributes.ProcessingDate,
			Granularity:    instance.Attributes.Granularity,
			Version:        instance.Attributes.Version,
		}
	}
	if !includeSegments {
		return reportResult, nil
	}

	appendSegments := func(index int, segments []asc.Resource[asc.AnalyticsReportSegmentAttributes]) {
		for _, segment := range segments {
			reportResult.Instances[index].Segments = append(reportResult.Instances[index].Segments, asc.AnalyticsReportGetSegment{
				ID:                segment.ID,
				DownloadURL:       segment.Attributes.URL,
				Checksum:          segment.Attributes.Checksum,
				SizeInBytes:       segment.Attributes.SizeInBytes,
				URLExpirationDate: segment.Attributes.URLExpirationDate,
			})
		}
	}

	if len(instances) == 1 {
		segments, err := fetchAnalyticsReportSegments(ctx, d, client, instances[0].ID)
		if err != nil {
			return asc.AnalyticsReportGetReport{}, fmt.Errorf("analytics view: failed to fetch segments: %w", err)
		}
		appendSegments(0, segments)
		return reportResult, nil
	}

	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var firstErr error
	var firstErrOnce sync.Once
	recordError := func(err error) {
		if err == nil {
			return
		}
		firstErrOnce.Do(func() {
			firstErr = err
			cancel()
		})
	}

	if segmentConcurrency <= 0 {
		segmentConcurrency = analyticsSegmentFetchConcurrency
	}
	workers := min(len(instances), segmentConcurrency)
	var nextIndex atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for {
				if workCtx.Err() != nil {
					return
				}
				index := int(nextIndex.Add(1) - 1)
				if index >= len(instances) {
					return
				}
				segments, err := fetchAnalyticsReportSegments(workCtx, d, client, instances[index].ID)
				if err != nil {
					recordError(fmt.Errorf("analytics view: failed to fetch segments: %w", err))
					return
				}
				appendSegments(index, segments)
			}
		}()
	}
	wg.Wait()

	if firstErr != nil {
		return asc.AnalyticsReportGetReport{}, firstErr
	}
	if err := ctx.Err(); err != nil {
		return asc.AnalyticsReportGetReport{}, err
	}
	return reportResult, nil
}
