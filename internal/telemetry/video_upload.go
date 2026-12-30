package telemetry

import (
	"context"
	"sync"
)

type videoUploadKey struct{}

type MediaUploadRecord struct {
	commandPath string
	FailedPhase string
	mu          sync.Mutex // uploads of several languages run at once
	count       int
	lastBucket  *string
}

func isVideoUpload(commandPath string) bool {
	return commandPath == "asc asset-library videos upload" || commandPath == "asc video-previews upload"
}

func WithMediaUploadRecord(ctx context.Context, commandPath string) (context.Context, *MediaUploadRecord) {
	if commandPath == "asc builds upload" || commandPath == "asc screenshots upload" {
		return ctx, &MediaUploadRecord{commandPath: commandPath}
	}
	if !isVideoUpload(commandPath) {
		return ctx, nil
	}
	record := &MediaUploadRecord{commandPath: commandPath}
	return context.WithValue(ctx, videoUploadKey{}, record), record
}

func RecordVideoUpload(ctx context.Context, size int64) {
	if record, ok := ctx.Value(videoUploadKey{}).(*MediaUploadRecord); ok {
		record.mu.Lock()
		defer record.mu.Unlock()
		record.count++
		record.lastBucket = videoSizeBucket(size)
	}
}

func (r *MediaUploadRecord) fields(commandPath string, exitCode int) (*string, *string) {
	if r == nil || r.commandPath != commandPath {
		return nil, nil
	}
	if exitCode == 0 {
		if r.count == 1 {
			return nil, r.lastBucket
		}
		return nil, nil
	}
	switch r.FailedPhase {
	case "reserve", "transfer", "commit", "processing":
		return new(r.FailedPhase), r.lastBucket
	}
	return nil, nil
}

func videoSizeBucket(size int64) *string {
	const mib = 1 << 20
	switch {
	case size <= 0:
		return nil
	case size < mib:
		return new("lt_1mb")
	case size < 10*mib:
		return new("1mb_10mb")
	case size < 50*mib:
		return new("10mb_50mb")
	case size < 100*mib:
		return new("50mb_100mb")
	case size < 250*mib:
		return new("100mb_250mb")
	default:
		return new("gte_250mb")
	}
}
