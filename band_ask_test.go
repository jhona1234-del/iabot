package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHandleAskValidation(t *testing.T) {
	// 1. Metodo GET -> 405
	reqGet := httptest.NewRequest(http.MethodGet, "/api/ask", nil)
	recGet := httptest.NewRecorder()
	handleAsk(recGet, reqGet)
	if recGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", recGet.Code)
	}
	var respGet map[string]interface{}
	if err := json.Unmarshal(recGet.Body.Bytes(), &respGet); err != nil {
		t.Fatalf("invalid JSON on 405: %v", err)
	}
	if respGet["success"] != false {
		t.Fatalf("expected success=false on 405")
	}

	// 2. JSON invalido -> 400
	reqBad := httptest.NewRequest(http.MethodPost, "/api/ask", bytes.NewBufferString("{bad"))
	recBad := httptest.NewRecorder()
	handleAsk(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid JSON, got %d", recBad.Code)
	}

	// 3. Pergunta vazia -> 400
	reqEmpty := httptest.NewRequest(http.MethodPost, "/api/ask", bytes.NewBufferString(`{"question":"   ","user":"Jhonatan"}`))
	recEmpty := httptest.NewRecorder()
	handleAsk(recEmpty, reqEmpty)
	if recEmpty.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty question, got %d", recEmpty.Code)
	}

	// 4. action=export_logs com content vazio -> 400
	reqExportEmpty := httptest.NewRequest(http.MethodPost, "/api/ask", bytes.NewBufferString(`{"action":"export_logs","format":"log","content":""}`))
	recExportEmpty := httptest.NewRecorder()
	handleAsk(recExportEmpty, reqExportEmpty)
	if recExportEmpty.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty export_logs content, got %d", recExportEmpty.Code)
	}
}

func TestHandleBandLogsValidation(t *testing.T) {
	reqGet := httptest.NewRequest(http.MethodGet, "/api/band/logs", nil)
	recGet := httptest.NewRecorder()
	handleBandLogs(recGet, reqGet)
	if recGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", recGet.Code)
	}

	reqBad := httptest.NewRequest(http.MethodPost, "/api/band/logs", bytes.NewBufferString("{bad"))
	recBad := httptest.NewRecorder()
	handleBandLogs(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid JSON, got %d", recBad.Code)
	}

	reqEmpty := httptest.NewRequest(http.MethodPost, "/api/band/logs", bytes.NewBufferString(`{"format":"json","content":"   "}`))
	recEmpty := httptest.NewRecorder()
	handleBandLogs(recEmpty, reqEmpty)
	if recEmpty.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty content, got %d", recEmpty.Code)
	}
}

func TestCleanBandAnswer(t *testing.T) {
	raw := "<b>Tudo</b> **certo** com __a casa__ e `luzes`. [[TRANSCRICAO: resumo oculto]]"
	got := cleanBandAnswer(raw)
	want := "Tudo certo com a casa e luzes."
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
