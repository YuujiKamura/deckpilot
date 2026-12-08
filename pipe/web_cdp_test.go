package pipe

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestPollWebCDP(t *testing.T) {
	for _, test := range []struct {
		name, final, want, wantErr string
	}{
		{"success", "OK|e30=", "{}", ""},
		{"denied", "ERR|cdp_origin_not_allowed", "", "cdp_origin_not_allowed"},
		{"malformed", "OK|!", "", "base64"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			count := 0
			result, err := pollWebCDP(ctx, "submit", time.Millisecond, func(_ context.Context, request string) (string, error) {
				count++
				if count == 1 && request == "submit" {
					return "OK|job=15", nil
				}
				if request != "WEB_CDP_RESULT|15" {
					t.Fatalf("unexpected request %q", request)
				}
				if count == 2 {
					return "PENDING", nil
				}
				return test.final, nil
			})
			if count != 3 || string(result) != test.want || (test.wantErr == "" && err != nil) ||
				(test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr))) {
				t.Fatalf("result=%q err=%v exchanges=%d", result, err, count)
			}
		})
	}
}

func TestPollWebCDPTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	_, err := pollWebCDP(ctx, "submit", time.Millisecond, func(_ context.Context, request string) (string, error) {
		if request == "submit" {
			return "OK|job=15", nil
		}
		return "PENDING", nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout = %v", err)
	}
}

func TestPollWebCDPRetriesExplicitRateLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	count := 0
	got, err := pollWebCDP(ctx, "submit", time.Millisecond, func(_ context.Context, request string) (string, error) {
		count++
		switch count {
		case 1, 2:
			if request != "submit" {
				t.Fatalf("submission request = %q", request)
			}
			if count == 1 {
				return "ERR|RATE_LIMITED|1", nil
			}
			return "OK|job=15", nil
		case 3, 4:
			if request != "WEB_CDP_RESULT|15" {
				t.Fatalf("poll request = %q", request)
			}
			if count == 3 {
				return "ERR|RATE_LIMITED|1", nil
			}
			return "OK|e30=", nil
		default:
			t.Fatalf("unexpected request %q", request)
			return "", nil
		}
	})
	if err != nil || string(got) != "{}" || count != 4 {
		t.Fatalf("result=%q err=%v exchanges=%d", got, err, count)
	}
}
