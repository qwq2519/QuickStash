package api

import (
	"context"
	"errors"
	"testing"
)

func TestSystemService_NilSafety(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		svc  *SystemService
	}{
		{name: "empty options", svc: NewSystemService(SystemOptions{})},
		{name: "nil receiver", svc: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.svc.OpenExternalURL(ctx, "https://example.com"); !errors.Is(err, errSystemServiceUnavailable) {
				t.Fatalf("OpenExternalURL err = %v, want %v", err, errSystemServiceUnavailable)
			}
			if _, err := tc.svc.GetMediaBaseURL(ctx); !errors.Is(err, errMediaServerUnavailable) {
				t.Fatalf("GetMediaBaseURL err = %v, want %v", err, errMediaServerUnavailable)
			}
		})
	}
}

func TestSystemService_GetMediaBaseURL(t *testing.T) {
	svc := NewSystemService(SystemOptions{
		MediaBaseURL: "  http://127.0.0.1:43210/secret-token/  ",
	})
	got, err := svc.GetMediaBaseURL(context.Background())
	if err != nil {
		t.Fatalf("GetMediaBaseURL: %v", err)
	}
	if got != "http://127.0.0.1:43210/secret-token" {
		t.Fatalf("GetMediaBaseURL = %q, want trimmed base URL", got)
	}
}

func TestSystemService_OpenExternalURLValidation(t *testing.T) {
	ctx := context.Background()
	var opened []string
	svc := NewSystemService(SystemOptions{
		OpenExternal: func(target string) error {
			opened = append(opened, target)
			return nil
		},
	})

	invalidCases := []string{
		"",
		"   ",
		"file:///C:/Windows/win.ini",
		"javascript:alert(1)",
		"ms-msdt:/id/PCWDiagnostic",
		"ftp://example.com/file.zip",
		"https://",
		"https://example.com/\r\nbad",
		"example.com/no-scheme",
	}
	for _, raw := range invalidCases {
		if err := svc.OpenExternalURL(ctx, raw); !errors.Is(err, errInvalidExternalURL) {
			t.Errorf("OpenExternalURL(%q) err = %v, want %v", raw, err, errInvalidExternalURL)
		}
	}
	if len(opened) != 0 {
		t.Fatalf("opener must not be called for invalid URLs, got %v", opened)
	}

	if err := svc.OpenExternalURL(ctx, "  HTTPS://Go.Dev/doc?tab=1#top  "); err != nil {
		t.Fatalf("OpenExternalURL valid failed: %v", err)
	}
	if len(opened) != 1 || opened[0] != "https://Go.Dev/doc?tab=1#top" {
		t.Fatalf("opened = %v, want [https://Go.Dev/doc?tab=1#top]", opened)
	}
}

func TestSystemService_OpenExternalURLPropagatesOpenerError(t *testing.T) {
	boom := errors.New("shell launch failed")
	svc := NewSystemService(SystemOptions{
		OpenExternal: func(string) error { return boom },
	})

	if err := svc.OpenExternalURL(context.Background(), "https://example.com"); !errors.Is(err, boom) {
		t.Fatalf("OpenExternalURL err = %v, want wrapped %v", err, boom)
	}
}
