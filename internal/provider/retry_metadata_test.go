package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name  string
		value string
		want  time.Duration
		ok    bool
	}{
		{name: "seconds", value: "3", want: 3 * time.Second, ok: true},
		{name: "zero", value: "0", ok: true},
		{name: "http_date", value: now.Add(5 * time.Second).Format(http.TimeFormat), want: 5 * time.Second, ok: true},
		{name: "past_date", value: now.Add(-time.Minute).Format(http.TimeFormat), ok: true},
		{name: "negative", value: "-1"},
		{name: "overflow", value: "9223372036854775807"},
		{name: "invalid", value: "later"},
		{name: "empty"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, ok := ParseRetryAfter(test.value, now)
			if ok != test.ok || got != test.want {
				t.Fatalf("ParseRetryAfter(%q) = %v, %v; want %v, %v", test.value, got, ok, test.want, test.ok)
			}
		})
	}
}

func TestMeteredTransportCapturesRetryAfterWithoutUsageLedger(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"message":"rate limited"}}`)
	}))
	defer server.Close()
	metadata := NewRetryMetadata()
	ctx := WithRetryMetadata(context.Background(), metadata)
	client := &http.Client{Transport: usageTransport{next: http.DefaultTransport}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d", response.StatusCode)
	}
	if got := metadata.TakeRetryAfter(); got != 7*time.Second {
		t.Fatalf("retryAfter = %v", got)
	}
	if metadata.TakeRetryAfter() != 0 {
		t.Fatal("retry hint leaked into the next logical request")
	}
}
