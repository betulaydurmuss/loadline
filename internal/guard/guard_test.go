package guard

import (
	"errors"
	"net/http"
	"net/url"
	"testing"
)

func TestLoopbackOnly(t *testing.T) {
	p := Loopback()
	for _, ok := range []string{"http://127.0.0.1:8080/", "http://localhost/", "https://api.localhost/x", "http://[::1]:9/", "http://127.9.9.9/", "http://LOCALHOST./"} {
		u, _ := url.Parse(ok)
		if err := p.Check(u); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"http://example.com/", "http://10.0.0.1/", "http://localhost.example.com/", "http://0.0.0.0/"} {
		u, _ := url.Parse(bad)
		err := p.Check(u)
		if !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if err := p.Check(nil); err == nil {
		t.Error("nil URL allowed")
	}
}

func TestAllow(t *testing.T) {
	p, err := New([]string{"staging.example.com", "10.1.0.0/16", " 192.168.1.5 ", "", "2001:db8::1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, ok := range []string{"http://Staging.Example.com/", "http://10.1.200.3/", "http://192.168.1.5:81/", "http://[2001:db8::1]/"} {
		u, _ := url.Parse(ok)
		if err := p.Check(u); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"http://example.com/", "http://10.2.0.1/", "http://192.168.1.6/", "http://www.staging.example.com/"} {
		u, _ := url.Parse(bad)
		if err := p.Check(u); err == nil {
			t.Errorf("%s allowed", bad)
		}
	}
	if len(p.Allowed()) != 4 {
		t.Errorf("allowed %v", p.Allowed())
	}
}

func TestNewErrors(t *testing.T) {
	for _, bad := range []string{"*", "0.0.0.0/0", "::/0", "10.0.0.0/99", "host:80", "user@host"} {
		if _, err := New([]string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestControl(t *testing.T) {
	p, _ := New([]string{"10.0.0.0/8"})
	if err := p.Control("tcp", "127.0.0.1:80", nil); err != nil {
		t.Error(err)
	}
	if err := p.Control("tcp", "10.3.4.5:80", nil); err != nil {
		t.Error(err)
	}
	for _, bad := range []string{"192.168.0.1:80", "nonsense", "example.com:80"} {
		if err := p.Control("tcp", bad, nil); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", bad, err)
		}
	}
	named, _ := New([]string{"api.example.com"})
	if err := named.Control("tcp", "203.0.113.7:443", nil); err != nil {
		t.Errorf("named host: %v", err)
	}
}

func TestRedirect(t *testing.T) {
	p := Loopback()
	req := func(s string) *http.Request {
		r, _ := http.NewRequest(http.MethodGet, s, nil)
		return r
	}
	if err := p.Redirect(req("http://127.0.0.1/next"), []*http.Request{req("http://127.0.0.1/")}); err != nil {
		t.Error(err)
	}
	if err := p.Redirect(req("http://example.com/"), nil); err == nil {
		t.Error("redirect away allowed")
	}
	if err := p.Redirect(req("http://127.0.0.1/"), make([]*http.Request, 10)); err == nil {
		t.Error("eleventh redirect allowed")
	}
}
