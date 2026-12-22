// SPDX-License-Identifier: MIT

package runtimesettings

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
)

// DefaultMaxHTTPBodyBytes is the default maximum JSON request body size (64 KiB)
// enforced by NewHTTPHandler for PUT and PATCH updates.
const DefaultMaxHTTPBodyBytes int64 = 64 << 10

type httpConfig struct {
	actorFn      func(*http.Request) string
	maxBodyBytes int64
}

// HTTPOption configures an HTTP handler created by NewHTTPHandler.
type HTTPOption func(*httpConfig)

// WithActorFunc configures a function that extracts the acting admin principal
// identifier from an inbound HTTP request for Registry.Set audit attribution.
func WithActorFunc(fn func(*http.Request) string) HTTPOption {
	return func(c *httpConfig) {
		c.actorFn = fn
	}
}

// WithMaxBodyBytes overrides the maximum JSON request body size accepted on
// PUT and PATCH requests. Non-positive values are ignored.
func WithMaxBodyBytes(n int64) HTTPOption {
	return func(c *httpConfig) {
		if n > 0 {
			c.maxBodyBytes = n
		}
	}
}

type settingsListResponse struct {
	Settings []Entry `json:"settings"`
}

type updateSettingRequest struct {
	Value *string `json:"value"`
}

type httpErrorResponse struct {
	Error string `json:"error"`
}

type decodeError struct {
	status  int
	message string
}

type httpHandler struct {
	reg          *Registry
	actorFn      func(*http.Request) string
	maxBodyBytes int64
}

// NewHTTPHandler returns a stdlib net/http handler exposing a Registry over JSON:
//
//   - GET /        -> 200 {"settings": [...]}
//   - GET /{key}   -> 200 Entry
//   - PUT /{key}   -> 200 updated Entry (JSON body {"value": "..."})
//   - PATCH /{key} -> 200 updated Entry (JSON body {"value": "..."})
//   - DELETE /{key} -> 200 default Entry
//
// Authentication and RBAC authorization are intentionally left to callers so
// this handler can be wrapped with any service-specific admin middleware.
func NewHTTPHandler(reg *Registry, opts ...HTTPOption) http.Handler {
	cfg := httpConfig{
		maxBodyBytes: DefaultMaxHTTPBodyBytes,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &httpHandler{
		reg:          reg,
		actorFn:      cfg.actorFn,
		maxBodyBytes: cfg.maxBodyBytes,
	}
}

func (h *httpHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.reg.isInitialized() {
		writeJSONError(w, http.StatusServiceUnavailable, "runtime settings registry unavailable")
		return
	}
	if isRootPath(r.URL) {
		h.handleList(w, r)
		return
	}
	key, ok := extractKeySegment(r.URL)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "unknown setting key")
		return
	}
	h.handleKey(w, r, key)
}

func isRootPath(u *url.URL) bool {
	return (u.Path == "" || u.Path == "/") && (u.RawPath == "" || u.RawPath == "/")
}

func (h *httpHandler) handleList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, settingsListResponse{Settings: h.reg.List()})
}

func (h *httpHandler) handleKey(w http.ResponseWriter, r *http.Request, key string) {
	if r.Method == http.MethodGet {
		h.handleGet(w, key)
		return
	}
	readOnly := h.reg.isReadOnly()
	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		if readOnly {
			w.Header().Set("Allow", http.MethodGet)
			writeJSONError(w, http.StatusMethodNotAllowed, "runtime settings registry is read-only")
			return
		}
		h.handleSet(w, r, key)
	case http.MethodDelete:
		if readOnly {
			w.Header().Set("Allow", http.MethodGet)
			writeJSONError(w, http.StatusMethodNotAllowed, "runtime settings registry is read-only")
			return
		}
		h.handleReset(w, r, key)
	default:
		allow := "GET, PUT, PATCH, DELETE"
		if readOnly {
			allow = http.MethodGet
		}
		w.Header().Set("Allow", allow)
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *httpHandler) handleGet(w http.ResponseWriter, key string) {
	entry, err := h.reg.Get(key)
	if err != nil {
		writeRegistryError(w, err, "failed to load setting")
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (h *httpHandler) handleSet(w http.ResponseWriter, r *http.Request, key string) {
	if !isAllowedJSONContentType(r.Header.Get("Content-Type")) {
		writeJSONError(w, http.StatusUnsupportedMediaType, "content type must be application/json")
		return
	}
	val, decErr := decodeUpdateValue(w, r, h.maxBodyBytes)
	if decErr != nil {
		writeJSONError(w, decErr.status, decErr.message)
		return
	}
	actor := ""
	if h.actorFn != nil {
		actor = h.actorFn(r)
	}
	entry, err := h.reg.Set(r.Context(), key, val, actor)
	if err != nil {
		if entry.Key != "" {
			writeJSONError(w, http.StatusInternalServerError, "setting saved but cache refresh failed")
			return
		}
		writeRegistryError(w, err, "failed to update setting")
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (h *httpHandler) handleReset(w http.ResponseWriter, r *http.Request, key string) {
	entry, err := h.reg.Reset(r.Context(), key)
	if err != nil {
		if entry.Key != "" {
			writeJSONError(w, http.StatusInternalServerError, "setting reset but cache refresh failed")
			return
		}
		writeRegistryError(w, err, "failed to reset setting")
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func isAllowedJSONContentType(raw string) bool {
	ct := strings.TrimSpace(raw)
	if ct == "" {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	return err == nil && mediaType == "application/json"
}

func extractKeySegment(u *url.URL) (string, bool) {
	if u.RawPath != "" && hasForbiddenRawPathEncoding(u.RawPath) {
		return "", false
	}
	key := strings.TrimPrefix(u.Path, "/")
	if validateDefinitionKey(key) != nil {
		return "", false
	}
	return key, true
}

func hasForbiddenRawPathEncoding(rawPath string) bool {
	for i := 0; i < len(rawPath); i++ {
		if rawPath[i] != '%' {
			continue
		}
		if i+2 >= len(rawPath) {
			return true
		}
		h1, h2 := asciiLowerByte(rawPath[i+1]), asciiLowerByte(rawPath[i+2])
		if (h1 == '2' && (h2 == 'f' || h2 == '5')) ||
			(h1 == '5' && h2 == 'c') ||
			(h1 == '0' && h2 == '0') {
			return true
		}
	}
	return false
}

func asciiLowerByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func decodeUpdateValue(w http.ResponseWriter, r *http.Request, maxBytes int64) (string, *decodeError) {
	if r.Body == nil || r.Body == http.NoBody {
		return "", &decodeError{status: http.StatusBadRequest, message: "request body is required"}
	}
	limited := http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(limited)
	dec.DisallowUnknownFields()

	var req updateSettingRequest
	if err := dec.Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return "", &decodeError{status: http.StatusRequestEntityTooLarge, message: "request body too large"}
		}
		if errors.Is(err, io.EOF) {
			return "", &decodeError{status: http.StatusBadRequest, message: "request body is required"}
		}
		return "", &decodeError{status: http.StatusBadRequest, message: "invalid JSON request body"}
	}

	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return "", &decodeError{status: http.StatusRequestEntityTooLarge, message: "request body too large"}
		}
		return "", &decodeError{status: http.StatusBadRequest, message: "invalid JSON request body"}
	}

	if req.Value == nil {
		return "", &decodeError{status: http.StatusBadRequest, message: "value field is required"}
	}
	return *req.Value, nil
}

func writeRegistryError(w http.ResponseWriter, err error, internalMsg string) {
	switch {
	case errors.Is(err, ErrUnknownKey):
		writeJSONError(w, http.StatusNotFound, "unknown setting key")
	case errors.Is(err, ErrInvalidValue):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	default:
		writeJSONError(w, http.StatusInternalServerError, internalMsg)
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	body, _ := json.Marshal(payload)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, httpErrorResponse{Error: message})
}
