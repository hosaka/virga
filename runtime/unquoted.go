package runtime

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
)

// unquoted is an error whose own text can quote an answer, and with it a secret, so it has a fixed one with the type of its cause.
type unquoted struct {
	err error
}

// Error is the fixed text.
func (u unquoted) Error() string {
	cause := u.err
	for next := cause; next != nil; next = errors.Unwrap(next) {
		cause = next
	}

	return fmt.Sprintf("the answer isn't HTTP or broke off (%T)", cause)
}

// Unwrap gives the error itself.
func (u unquoted) Unwrap() error {
	return u.err
}

// unquote is err, of a request under ctx or of the body of its answer, without the answer. An error of a known kind quotes none and stays as it is.
func unquote(ctx context.Context, err error) error {
	if err == nil || isOfContext(ctx, err) || isOfConnection(err) || isCanceled(err) || isClosedIdle(err) {
		return err
	}

	return unquoted{err}
}

// isOfContext reports whether err is that a context was cancelled, or why ctx ended.
func isOfContext(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.Cause(ctx))
}

// isOfConnection reports whether err is of the network, a deadline's included, or of TLS, or the end of what came.
func isOfConnection(err error) bool {
	// A url.Error is a net.Error whatever it wraps.
	request, ok := errors.AsType[*url.Error](err)
	if ok {
		return isOfConnection(request.Err)
	}

	_, network := errors.AsType[net.Error](err)
	_, record := errors.AsType[tls.RecordHeaderError](err)

	return network || record || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// isCanceled reports whether err is net/http's own for a request that an http.Client's Timeout ended. It isn't exported, so its whole text says that it is the one.
func isCanceled(err error) bool {
	text := err.Error()

	return text == "net/http: request canceled" || text == "net/http: request canceled while waiting for connection"
}

// isClosedIdle reports whether err is net/http's own for a connection that the server closed before the request reached it, by its whole text too.
func isClosedIdle(err error) bool {
	return err.Error() == "http: server closed idle connection"
}

// unquotedBody is the body of an answer to a request under ctx. An error of its reads can quote a trailer.
type unquotedBody struct {
	io.ReadCloser

	ctx context.Context
}

// Read reads the body.
func (b unquotedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)

	return n, unquote(b.ctx, err)
}

// unquoteAnswer has no later error quote resp, the answer to a request under ctx.
func unquoteAnswer(ctx context.Context, resp *http.Response) {
	// An http.Client that can't follow a Location quotes it.
	_, err := resp.Location()
	if err != nil {
		resp.Header.Del("Location")
	}

	// The body of an upgrade is written to, so it stays as it is.
	if resp.StatusCode != http.StatusSwitchingProtocols {
		resp.Body = unquotedBody{ReadCloser: resp.Body, ctx: ctx}
	}
}
