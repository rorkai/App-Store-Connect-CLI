package itunes

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

type httpStatusError struct {
	operation  string
	statusCode int
}

func (e *httpStatusError) Error() string {
	return fmt.Sprintf("%s request returned status %d", e.operation, e.statusCode)
}

func (e *httpStatusError) HTTPStatusCode() int {
	return e.statusCode
}

func (e *httpStatusError) PublicStorefrontError() bool {
	return true
}

type notFoundError struct {
	message string
}

func (e *notFoundError) Error() string {
	return e.message
}

func (e *notFoundError) Unwrap() error {
	return asc.ErrNotFound
}

type responseParseError struct {
	operation string
	err       error
}

func (e *responseParseError) Error() string {
	return fmt.Sprintf("failed to parse %s response: %v", e.operation, e.err)
}

func (e *responseParseError) Unwrap() error {
	return e.err
}

func (e *responseParseError) MalformedUpstreamResponse() bool {
	_, syntaxErr := errors.AsType[*json.SyntaxError](e.err)
	return syntaxErr || errors.Is(e.err, io.EOF) || errors.Is(e.err, io.ErrUnexpectedEOF)
}
