// SPDX-License-Identifier: MIT

package httputil_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abeta-dev/go-libs/apperror"
	"github.com/abeta-dev/go-libs/httputil"
)

type mockAPIError struct {
	status int
	code   string
	msg    string
}

func (m mockAPIError) Error() string   { return m.msg }
func (m mockAPIError) GetStatus() int  { return m.status }
func (m mockAPIError) GetCode() string { return m.code }

func TestOK_WritesJSON(t *testing.T) {
	w := httptest.NewRecorder()
	httputil.OK(w, map[string]string{"status": "ok"})

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/json; charset=utf-8", w.Header().Get("Content-Type"))

	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "ok", body["status"])
}

func TestCreated_WritesJSON(t *testing.T) {
	w := httptest.NewRecorder()
	httputil.Created(w, map[string]string{"id": "abc"})
	assert.Equal(t, http.StatusCreated, w.Code)
}

func TestNoContent(t *testing.T) {
	w := httptest.NewRecorder()
	httputil.NoContent(w)
	assert.Equal(t, http.StatusNoContent, w.Code)
}

func TestError_WritesErrorJSON(t *testing.T) {
	w := httptest.NewRecorder()
	httputil.Error(w, "something went wrong", http.StatusBadRequest)

	assert.Equal(t, http.StatusBadRequest, w.Code)

	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "something went wrong", body["error"])
}

func TestErrorFromDomain_AppError(t *testing.T) {
	w := httptest.NewRecorder()
	mock := mockAPIError{status: http.StatusNotFound, code: "NOT_FOUND", msg: "user not found"}
	httputil.ErrorFromDomain(w, mock)

	assert.Equal(t, http.StatusNotFound, w.Code)

	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "user not found", body["error"])
	assert.Equal(t, "NOT_FOUND", body["code"])
}

func TestErrorFromDomain_FallsBackTo500(t *testing.T) {
	w := httptest.NewRecorder()
	httputil.ErrorFromDomain(w, errors.New("pq: password authentication failed for user dbadmin at 10.0.0.5"))

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	var body httputil.ErrResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "internal server error", body.Error)
	assert.NotContains(t, body.Error, "dbadmin")
	assert.NotContains(t, body.Error, "10.0.0.5")
	assert.Equal(t, "INTERNAL_ERROR", body.Code)
}

func TestErrorFromDomain_AppErrorDoesNotLeakWrappedCause(t *testing.T) {
	w := httptest.NewRecorder()
	wrapped := apperror.Wrap(
		errors.New("pq: relation secret_ledger does not exist on host 10.1.2.3"),
		apperror.CodeInternal,
		"unable to load account",
	)
	httputil.ErrorFromDomain(w, wrapped)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	var body httputil.ErrResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "unable to load account", body.Error)
	assert.NotContains(t, body.Error, "secret_ledger")
	assert.NotContains(t, body.Error, "10.1.2.3")
	assert.Equal(t, "INTERNAL", body.Code)

	// Empty Message falls back to standard HTTP status text
	wEmpty := httptest.NewRecorder()
	httputil.ErrorFromDomain(wEmpty, apperror.Internal(""))
	assert.Equal(t, http.StatusInternalServerError, wEmpty.Code)
	var emptyBody httputil.ErrResponse
	require.NoError(t, json.NewDecoder(wEmpty.Body).Decode(&emptyBody))
	assert.Equal(t, http.StatusText(http.StatusInternalServerError), emptyBody.Error)
	assert.Equal(t, "INTERNAL", emptyBody.Code)
}

func TestValidationError(t *testing.T) {
	w := httptest.NewRecorder()
	httputil.ValidationError(w, "invalid field name")

	assert.Equal(t, http.StatusBadRequest, w.Code)

	var body httputil.ErrResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "invalid field name", body.Error)
	assert.Equal(t, "VALIDATION_ERROR", body.Code)
}

func TestErrorFromDomain_WithAppError(t *testing.T) {
	// mockAPIError verifies that any APIError implementation works.
	// We also verify that custom domain errors with details work seamlessly.
	w := httptest.NewRecorder()
	mock := mockAPIError{status: http.StatusForbidden, code: "FORBIDDEN", msg: "access denied"}
	httputil.ErrorFromDomain(w, mock)

	assert.Equal(t, http.StatusForbidden, w.Code)
	var body httputil.ErrResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "access denied", body.Error)
	assert.Equal(t, "FORBIDDEN", body.Code)
}
