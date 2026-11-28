package tlscert

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"
)

// Modes of --tls-from-sunshine.
const (
	SunshineAuto = "auto" // Sunshine's certificate when readable, Sunlight's otherwise
	SunshineOn   = "on"   // Sunshine's certificate or fail
	SunshineOff  = "off"  // Sunlight's own certificate
)

// Kinds of served certificate (/v1/info tls_source).
const (
	KindSunshine = "sunshine"
	KindSunlight = "sunlight"
)

// Source is the certificate the HTTPS server presents, reloaded when
// Sunshine's files change (Sunshine regenerates them on a reset).
type Source struct {
	mode              string
	certPath, keyPath string // Sunshine's files ("" when unknown)
	log               *slog.Logger

	mu       sync.Mutex
	cert     *tls.Certificate
	fp       string
	kind     string
	stamp    string // size and mtime of Sunshine's files when last loaded
	failing  bool   // last reload attempt failed (logged once)
	onChange []func(fingerprint, kind string)
}

// NewSource picks the certificate for mode. own loads (or creates)
// Sunlight's own certificate; certPath and keyPath are Sunshine's.
func NewSource(mode, certPath, keyPath string, own func() (tls.Certificate, error), log *slog.Logger) (*Source, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	switch mode {
	case "":
		mode = SunshineAuto
	case SunshineAuto, SunshineOn, SunshineOff:
	default:
		return nil, fmt.Errorf("--tls-from-sunshine: %q is not auto, on or off", mode)
	}
	s := &Source{mode: mode, certPath: certPath, keyPath: keyPath, log: log}
	if mode != SunshineOff {
		cert, stamp, err := s.loadSunshine()
		if err == nil {
			s.set(&cert, KindSunshine, stamp)
			return s, nil
		}
		if mode == SunshineOn {
			return nil, fmt.Errorf("--tls-from-sunshine=on: %w", err)
		}
		log.Info("serving Sunlight's own certificate: Sunshine's is not readable", "err", err.Error())
	}
	cert, err := own()
	if err != nil {
		return nil, err
	}
	s.set(&cert, KindSunlight, "")
	return s, nil
}

func (s *Source) loadSunshine() (tls.Certificate, string, error) {
	if s.certPath == "" || s.keyPath == "" {
		return tls.Certificate{}, "", fmt.Errorf("Sunshine's config directory was not found")
	}
	stamp, err := fileStamp(s.certPath, s.keyPath)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	cert, err := tls.LoadX509KeyPair(s.certPath, s.keyPath)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("Sunshine certificate: %w", err)
	}
	return cert, stamp, nil
}

func fileStamp(paths ...string) (string, error) {
	var out string
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			return "", err
		}
		out += fmt.Sprintf("%s:%d:%d;", p, fi.Size(), fi.ModTime().UnixNano())
	}
	return out, nil
}

func (s *Source) set(cert *tls.Certificate, kind, stamp string) {
	s.mu.Lock()
	changed := s.cert != nil && Fingerprint(*cert) != s.fp
	s.cert, s.fp, s.kind, s.stamp = cert, Fingerprint(*cert), kind, stamp
	listeners := append([]func(string, string){}, s.onChange...)
	fp := s.fp
	s.mu.Unlock()
	if changed {
		for _, f := range listeners {
			f(fp, kind)
		}
	}
}

// OnChange registers f, called with the new fingerprint and kind when the
// served certificate changes.
func (s *Source) OnChange(f func(fingerprint, kind string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onChange = append(s.onChange, f)
}

// GetCertificate is the tls.Config hook.
func (s *Source) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cert, nil
}

// Fingerprint is the SHA-256 of the served certificate (DER, lowercase hex).
func (s *Source) Fingerprint() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fp
}

// Kind is KindSunshine or KindSunlight.
func (s *Source) Kind() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.kind
}

// Reload loads Sunshine's files again when they changed. A Sunshine
// certificate that becomes unreadable is kept (clients pinned it); in auto
// mode, Sunlight's own certificate is replaced once Sunshine's is readable.
func (s *Source) Reload() {
	if s.mode == SunshineOff {
		return
	}
	stamp, err := fileStamp(s.certPath, s.keyPath)
	s.mu.Lock()
	same := err == nil && stamp == s.stamp
	s.mu.Unlock()
	if same {
		return
	}
	cert, stamp, err := s.loadSunshine()
	if err != nil {
		s.mu.Lock()
		first := !s.failing
		s.failing = true
		s.mu.Unlock()
		if first && s.Kind() == KindSunshine {
			s.log.Warn("Sunshine certificate unreadable, still serving the last one", "err", err.Error())
		}
		return
	}
	s.mu.Lock()
	s.failing = false
	old := s.fp
	s.mu.Unlock()
	s.set(&cert, KindSunshine, stamp)
	if fp := Fingerprint(cert); fp != old {
		s.log.Warn("now serving Sunshine's certificate (it changed): the fingerprint changed", "fingerprint", fp)
	}
}

// Run calls Reload every interval.
func (s *Source) Run(ctx context.Context, interval time.Duration) {
	if s.mode == SunshineOff {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Reload()
		}
	}
}
