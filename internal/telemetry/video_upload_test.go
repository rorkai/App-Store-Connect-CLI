package telemetry

import "testing"

func TestVideoUploadFields(t *testing.T) {
	setTelemetryTestHome(t)
	const command = "asc asset-library videos upload"
	ctx, record := WithMediaUploadRecord(t.Context(), command)
	event := func(path string, code int, phase string) Event {
		record.FailedPhase = phase
		got, ok := BuildEventWithContext(path, "1.2.3", 0, code, EventContext{MediaUpload: record})
		if !ok {
			t.Fatalf("no event for %s", path)
		}
		return got
	}
	RecordVideoUpload(ctx, 250<<20)
	got := event(command, 0, "transfer")
	if got.UploadPhase != nil || got.UploadSizeBucket == nil || *got.UploadSizeBucket != "gte_250mb" {
		t.Fatalf("successful upload = %+v", got)
	}
	got = event(command, 1, "commit")
	if got.UploadPhase == nil || *got.UploadPhase != "commit" || got.UploadSizeBucket == nil || *got.UploadSizeBucket != "gte_250mb" {
		t.Fatalf("failed upload = %+v", got)
	}
	ctx, record = WithMediaUploadRecord(t.Context(), "asc video-previews upload")
	RecordVideoUpload(ctx, 5)
	RecordVideoUpload(ctx, 1<<20)
	got = event("asc video-previews upload", 1, "processing")
	if got.UploadSizeBucket == nil || *got.UploadSizeBucket != "1mb_10mb" {
		t.Errorf("failure after uploads one by one = %+v, want the size of the last video", got)
	}
	MarkVideoUploadsOverlap(ctx)
	got = event("asc video-previews upload", 1, "processing")
	if got.UploadPhase == nil || got.UploadSizeBucket != nil {
		t.Errorf("failure among overlapping uploads = %+v, want a phase and no size", got)
	}
	for _, e := range []Event{
		event("asc video-previews upload", 0, ""),
		event("asc video-previews upload", 1, "clip.mov"),
		event("asc screenshots upload", 1, "transfer"),
		event("asc builds upload", 1, "transfer"),
	} {
		if e.UploadPhase != nil || e.UploadSizeBucket != nil {
			t.Errorf("unexpected video fields for %s", e.CommandPath)
		}
	}
}
