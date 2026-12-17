package asc

import (
	"context"
	"errors"
)

// UploadPhase names the step of a media upload that was running when it
// stopped: reserving the asset, transferring its bytes to Apple's upload
// hosts, committing the transfer, or waiting for Apple to process it.
type UploadPhase string

const (
	UploadPhaseReserve    UploadPhase = "reserve"
	UploadPhaseTransfer   UploadPhase = "transfer"
	UploadPhaseCommit     UploadPhase = "commit"
	UploadPhaseProcessing UploadPhase = "processing"
)

// uploadPhaseError marks err with the upload step it came from without
// changing its text.
type uploadPhaseError struct {
	phase UploadPhase
	err   error
}

func (e *uploadPhaseError) Error() string { return e.err.Error() }

func (e *uploadPhaseError) Unwrap() error { return e.err }

// WithUploadPhase marks err as a failure in phase. A nil err stays nil.
func WithUploadPhase(phase UploadPhase, err error) error {
	if err == nil {
		return nil
	}
	return &uploadPhaseError{phase: phase, err: err}
}

// UploadPhaseOf returns the upload step err came from, or "" when err is not
// marked with one.
func UploadPhaseOf(err error) UploadPhase {
	if marked, ok := errors.AsType[*uploadPhaseError](err); ok {
		return marked.phase
	}
	return ""
}

// ErrUploadDeadline marks an error caused by the deadline that
// ASC_UPLOAD_TIMEOUT controls, so the error hint names that setting even when
// the message itself does not mention an upload.
var ErrUploadDeadline = errors.New("upload deadline reached")

type uploadDeadlineError struct{ error }

func (e uploadDeadlineError) Unwrap() []error { return []error{e.error, ErrUploadDeadline} }

// MarkUploadDeadline marks a deadline error as an upload deadline. Callers use
// it only where the upload context, not a request context, bounds the work.
// Other errors are returned unchanged.
func MarkUploadDeadline(err error) error {
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return uploadDeadlineError{err}
}
