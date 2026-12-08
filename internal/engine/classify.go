package engine

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"strings"
	"syscall"

	"github.com/betulaydurmuss/loadline/internal/guard"
)

// Error classes.
const (
	ErrTimeout  = "timeout"
	ErrRefused  = "refused"
	ErrReset    = "reset"
	ErrClosed   = "closed early"
	ErrDNS      = "dns"
	ErrTLS      = "tls"
	ErrBlocked  = "blocked"
	ErrCanceled = "canceled"
	ErrOther    = "other"
)

// Classify names the kind of failure behind err, so that a thousand
// "connection refused" errors read as one line.
func Classify(err error) string {
	if err == nil {
		return ""
	}
	var (
		netErr  net.Error
		dnsErr  *net.DNSError
		certErr *tls.CertificateVerificationError
		unknown x509.UnknownAuthorityError
		recErr  tls.RecordHeaderError
	)
	msg := err.Error()
	switch {
	case errors.Is(err, guard.ErrRefused):
		return ErrBlocked
	case errors.Is(err, context.Canceled):
		return ErrCanceled
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return ErrTimeout
	case errors.As(err, &dnsErr):
		return ErrDNS
	case errors.Is(err, syscall.ECONNREFUSED), strings.Contains(msg, "connection refused"), strings.Contains(msg, "actively refused"):
		return ErrRefused
	case errors.Is(err, syscall.ECONNRESET), strings.Contains(msg, "connection reset"), strings.Contains(msg, "forcibly closed"):
		return ErrReset
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), strings.Contains(msg, "server closed"):
		return ErrClosed
	case errors.As(err, &certErr), errors.As(err, &unknown), errors.As(err, &recErr), strings.Contains(msg, "tls:"):
		return ErrTLS
	}
	return ErrOther
}
