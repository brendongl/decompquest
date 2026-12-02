package main

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

func TestQuotaProtocolOnlyReadsLimits(t *testing.T) {
	// Real duplex pipes enforce initialization ordering, without starting Codex
	// or reading any credentials. The fake server sees exactly three messages.
	requestsR, requestsW := io.Pipe()
	responsesR, responsesW := io.Pipe()
	defer requestsR.Close()
	defer requestsW.Close()
	defer responsesR.Close()
	defer responsesW.Close()
	errs := make(chan error, 1)
	methods := make(chan []string, 1)
	go func() {
		dec := json.NewDecoder(requestsR)
		enc := json.NewEncoder(responsesW)
		var received []string
		for i := 0; i < 3; i++ {
			var msg struct {
				Method string `json:"method"`
				ID     *int   `json:"id"`
			}
			if err := dec.Decode(&msg); err != nil {
				errs <- err
				return
			}
			received = append(received, msg.Method)
			if i == 0 {
				if err := enc.Encode(map[string]any{"method": "account/updated", "params": map[string]string{"ignored": "private-account-field"}}); err != nil {
					errs <- err
					return
				}
				if err := enc.Encode(map[string]any{"id": 0, "result": map[string]string{"userAgent": "fixture"}}); err != nil {
					errs <- err
					return
				}
			}
			if i == 2 {
				_, err := io.WriteString(responsesW, `{"id":1,"result":{"rateLimits":{"limitId":"codex","primary":{"usedPercent":22,"windowDurationMins":300,"resetsAt":1900000000},"secondary":{"usedPercent":44,"windowDurationMins":10080,"resetsAt":1900100000}}}}`+"\n")
				if err != nil {
					errs <- err
					return
				}
			}
		}
		methods <- received
		errs <- nil
	}()
	observed := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	q, err := readCodexQuotaProtocol(requestsW, responsesR, func() time.Time { return observed })
	if err != nil {
		t.Fatal(err)
	}
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	got := <-methods
	if strings.Join(got, ",") != "initialize,initialized,account/rateLimits/read" {
		t.Fatalf("unexpected methods: %v", got)
	}
	if q.WeeklyPercent != 44 || len(q.Windows) != 2 || q.Provider != "codex" || !q.ObservedAt.Equal(observed) {
		t.Fatalf("bad quota: %+v", q)
	}
}

func TestQuotaErrorsNeverExposeRawAccountData(t *testing.T) {
	for _, response := range []string{
		`{"id":0,"error":{"message":"secret@example.invalid token=do-not-print"}}`,
		`{"id":7,"method":"account/chatgptAuthTokens/refresh","params":{"token":"do-not-print"}}`,
		`{"id":0,"result":{}}` + "\n" + `{"id":1,"error":{"message":"secret@example.invalid token=do-not-print"}}`,
	} {
		var input bytes.Buffer
		_, err := readCodexQuotaProtocol(&input, strings.NewReader(response+"\n"), time.Now)
		if err == nil {
			t.Fatal("bad response accepted")
		}
		if strings.Contains(err.Error(), "secret@") || strings.Contains(err.Error(), "do-not-print") {
			t.Fatalf("private error leaked: %v", err)
		}
		if strings.Contains(input.String(), "login") || strings.Contains(input.String(), "turn/start") || strings.Contains(input.String(), "refresh") {
			t.Fatal("read-only flow emitted privileged request")
		}
	}
}

func TestQuotaMultipleBucketsAndUnknownWeekly(t *testing.T) {
	raw := []byte(`{"rateLimits":{"limitId":"codex","primary":{"usedPercent":0,"windowDurationMins":300}},"rateLimitsByLimitId":{"codex":{"limitId":"codex","primary":{"usedPercent":25,"windowDurationMins":300}},"model-special":{"limitId":"model-special","secondary":{"usedPercent":91,"windowDurationMins":10080}},"secret@example.invalid":{"primary":{"usedPercent":7,"windowDurationMins":10080}}}}`)
	q, err := parseCodexAccountQuota(raw, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if q.WeeklyPercent != -1 || len(q.Windows) != 2 || q.Windows[0].UsedPercent != 25 {
		t.Fatalf("model bucket confused with account quota: %+v", q)
	}
}

func TestQuotaMissingOrInvalidValuesNotZero(t *testing.T) {
	for _, raw := range []string{
		`{}`, `{"rateLimits":null}`, `{"rateLimits":{"primary":{"windowDurationMins":10080}}}`, `{"rateLimits":{"primary":{"usedPercent":null,"windowDurationMins":10080}}}`, `{"rateLimits":{"primary":{"usedPercent":101,"windowDurationMins":10080}}}`, `{"rateLimits":{"primary":{"usedPercent":-1,"windowDurationMins":10080}}}`, `{"rateLimits":{"primary":{"usedPercent":5,"windowDurationMins":0}}}`,
	} {
		q, err := parseCodexAccountQuota([]byte(raw), time.Now())
		if err == nil || q.WeeklyPercent != -1 {
			t.Fatalf("invalid usage accepted %s: %+v %v", raw, q, err)
		}
	}
	q, err := parseCodexAccountQuota([]byte(`{"rateLimits":{"secondary":{"usedPercent":0,"windowDurationMins":10080}}}`), time.Now())
	if err != nil || q.WeeklyPercent != 0 {
		t.Fatalf("genuine zero rejected: %+v %v", q, err)
	}
}

func TestQuotaProtocolOutputBound(t *testing.T) {
	for _, data := range []string{strings.Repeat("x", (256<<10)+1), strings.Repeat(`{"method":"ignored"}`+"\n", 129)} {
		var input bytes.Buffer
		if _, err := readCodexQuotaProtocol(&input, strings.NewReader(data), time.Now); err == nil {
			t.Fatal("unbounded response accepted")
		}
	}
}
