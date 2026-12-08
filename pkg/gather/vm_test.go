package gather

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVMGatherHTTPErrorBody(t *testing.T) {
	const maxBodySize = 4 << 10
	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "validation", body: `{"error":"invalid time range"}`},
		{name: "empty"},
		{name: "bounded", body: strings.Repeat("x", maxBodySize) + "discarded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()

			res, err := doVMGatherRequest(context.Background(), t, http.MethodPost, server.URL, nil, "/api/export/start")
			if res != nil || err == nil {
				t.Fatalf("got response %v, error %v; want nil response and HTTP error", res, err)
			}
			want := fmt.Sprintf("unexpected status code from /api/export/start: %d; response body: %q",
				http.StatusBadRequest, tc.body[:min(len(tc.body), maxBodySize)])
			if err.Error() != want {
				t.Fatalf("got error %q; want %q", err, want)
			}
		})
	}
}

func TestVMGatherHTTPBodyReadError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "partial")
	}))
	defer server.Close()

	_, err := doVMGatherRequest(context.Background(), t, http.MethodGet, server.URL, nil, "/api/export/status")
	if !errors.Is(err, io.ErrUnexpectedEOF) || !strings.Contains(err.Error(), `response body: "partial"`) {
		t.Fatalf("got error %v; want partial body and unexpected EOF", err)
	}
}

func TestVMGatherHTTPSuccessBody(t *testing.T) {
	const body = `{"job_id":"export"}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()

	res, err := doVMGatherRequest(context.Background(), t, http.MethodGet, server.URL, nil, "/api/export/start")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	got, err := io.ReadAll(res.Body)
	if err != nil || string(got) != body {
		t.Fatalf("got body %q, error %v; want %q", got, err, body)
	}
}

func TestIsRetriableVMGatherExportErrorMatchesExportFailure(t *testing.T) {
	if !isRetriableVMGatherExportError(errVMGatherExportFailed) {
		t.Fatal("expected errVMGatherExportFailed to be retriable")
	}
}

func TestIsRetriableVMGatherExportErrorRejectsOtherErrors(t *testing.T) {
	if isRetriableVMGatherExportError(errors.New("boom")) {
		t.Fatal("expected unrelated error to not be retriable")
	}
}
