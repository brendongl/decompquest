package main

// Read-only Codex account limits through its stable local app-server protocol.
// No threads, model turns, login flows, resets or messages are ever requested.
// Protocol: https://learn.chatgpt.com/docs/app-server
import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"regexp"
	"sort"
	"time"
)

type quotaWindow struct {
	Bucket             string  `json:"bucket"`
	Window             string  `json:"window"`
	UsedPercent        float64 `json:"usedPercent"`
	WindowDurationMins int     `json:"windowDurationMins"`
	ResetsAt           int64   `json:"resetsAt,omitempty"`
}
type accountQuota struct {
	Provider      string        `json:"provider"`
	ObservedAt    time.Time     `json:"observedAt"`
	WeeklyPercent float64       `json:"weeklyPercent"`
	Windows       []quotaWindow `json:"windows"`
}

// The official CLI owns its authentication. This app
// never opens its auth files, initiates sign-in or implements token refresh.
func refreshCodexQuota(ctx context.Context) (accountQuota, error) {
	bin := findTool("codex")
	if bin == "" {
		return accountQuota{}, errors.New("Codex is not installed yet. Connect ChatGPT in Settings, then refresh usage again.")
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := newCmd(bin, "app-server", "--listen", "stdio://")
	cmd.WaitDelay = 2 * time.Second
	cmd.Stderr = io.Discard
	input, err := cmd.StdinPipe()
	if err != nil {
		return accountQuota{}, errors.New("Could not open the Codex usage reader.")
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return accountQuota{}, errors.New("Could not open the Codex usage reader.")
	}
	if err := cmd.Start(); err != nil {
		input.Close()
		output.Close()
		return accountQuota{}, errors.New("Codex could not start its usage reader. Update or reconnect Codex, then try again.")
	}
	afterStart(cmd)
	stop := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-ctx.Done():
			killTree(cmd)
			output.Close() // a helper outside the process group can retain stdout
		case <-stop:
		}
	}()
	defer func() {
		close(stop)
		<-stopped
		input.Close()
		output.Close()
		killTree(cmd)
		_ = cmd.Wait()
		afterWait(cmd)
	}()
	q, err := readCodexQuotaProtocol(input, output, time.Now)
	if ctx.Err() != nil {
		return accountQuota{}, errors.New("The Codex usage check timed out or was cancelled. Your shift and login were not changed.")
	}
	return q, err
}

func readCodexQuotaProtocol(input io.Writer, output io.Reader, now func() time.Time) (accountQuota, error) {
	enc := json.NewEncoder(input)
	send := func(v any) error {
		if err := enc.Encode(v); err != nil {
			return errors.New("Codex closed its usage connection. Your login was not changed.")
		}
		return nil
	}
	if err := send(map[string]any{"method": "initialize", "id": 0, "params": map[string]any{"clientInfo": map[string]string{"name": "decompquest", "title": "DecompQuest", "version": version}}}); err != nil {
		return accountQuota{}, err
	}
	scanner := bufio.NewScanner(io.LimitReader(output, 2<<20))
	scanner.Buffer(make([]byte, 4096), 256<<10)
	wait := func(id int) (json.RawMessage, error) {
		for n := 0; n < 128 && scanner.Scan(); n++ {
			var msg struct {
				ID     *int            `json:"id"`
				Method string          `json:"method"`
				Result json.RawMessage `json:"result"`
				Error  json.RawMessage `json:"error"`
			}
			if json.Unmarshal(scanner.Bytes(), &msg) != nil {
				return nil, errors.New("Codex returned an unreadable usage response. Try updating Codex.")
			}
			if msg.Method != "" && msg.ID != nil {
				return nil, errors.New("Codex needs attention before usage can be read. Check its official sign-in; DecompQuest did not change your login.")
			}
			if msg.ID == nil || *msg.ID != id {
				continue
			}
			if len(msg.Error) > 0 && string(msg.Error) != "null" {
				return nil, errors.New("Codex could not provide account limits. Check your connection and official Codex sign-in, then retry. Your login was not changed.")
			}
			if len(msg.Result) == 0 || string(msg.Result) == "null" {
				return nil, errors.New("Codex did not return usage data. Usage remaining is unknown.")
			}
			return msg.Result, nil
		}
		return nil, errors.New("Codex did not finish its usage response within the safety limits. Usage remaining is unknown.")
	}
	if _, err := wait(0); err != nil {
		return accountQuota{}, err
	}
	if err := send(map[string]any{"method": "initialized", "params": map[string]any{}}); err != nil {
		return accountQuota{}, err
	}
	if err := send(map[string]any{"method": "account/rateLimits/read", "id": 1}); err != nil {
		return accountQuota{}, err
	}
	result, err := wait(1)
	if err != nil {
		return accountQuota{}, err
	}
	return parseCodexAccountQuota(result, now())
}

type quotaRawWindow struct {
	Used    *float64 `json:"usedPercent"`
	Minutes *int     `json:"windowDurationMins"`
	Reset   *int64   `json:"resetsAt"`
}
type quotaRawBucket struct {
	ID        string          `json:"limitId"`
	Primary   *quotaRawWindow `json:"primary"`
	Secondary *quotaRawWindow `json:"secondary"`
}

var quotaBucketPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)

func parseCodexAccountQuota(raw []byte, now time.Time) (accountQuota, error) {
	q := accountQuota{Provider: "codex", ObservedAt: now, WeeklyPercent: -1, Windows: []quotaWindow{}}
	var result struct {
		Limits  *quotaRawBucket           `json:"rateLimits"`
		Buckets map[string]quotaRawBucket `json:"rateLimitsByLimitId"`
	}
	if len(raw) > 256<<10 || json.Unmarshal(raw, &result) != nil || len(result.Buckets) > 32 {
		return q, errors.New("Codex returned invalid account limits. Usage remaining is unknown.")
	}
	buckets := result.Buckets
	if buckets == nil {
		buckets = map[string]quotaRawBucket{}
	}
	if result.Limits != nil {
		id := result.Limits.ID
		if id == "" {
			id = "codex"
		}
		if _, ok := buckets[id]; !ok {
			buckets[id] = *result.Limits
		}
	}
	ids := make([]string, 0, len(buckets))
	for id := range buckets {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if !quotaBucketPattern.MatchString(id) {
			continue
		}
		b := buckets[id]
		if b.ID != "" && b.ID != id {
			continue
		}
		for _, entry := range []struct {
			name string
			w    *quotaRawWindow
		}{{"primary", b.Primary}, {"secondary", b.Secondary}} {
			w := entry.w
			if w == nil || w.Used == nil || w.Minutes == nil || math.IsNaN(*w.Used) || math.IsInf(*w.Used, 0) || *w.Used < 0 || *w.Used > 100 || *w.Minutes <= 0 || *w.Minutes > 5256000 {
				continue
			}
			window := quotaWindow{Bucket: id, Window: entry.name, UsedPercent: *w.Used, WindowDurationMins: *w.Minutes}
			if w.Reset != nil && *w.Reset > 0 && *w.Reset <= 4102444800 {
				window.ResetsAt = *w.Reset
			}
			q.Windows = append(q.Windows, window)
			if id == "codex" && window.WindowDurationMins == 10080 {
				if q.WeeklyPercent < window.UsedPercent {
					q.WeeklyPercent = window.UsedPercent
				}
			}
		}
	}
	if len(q.Windows) == 0 {
		return q, errors.New("Your signed-in Codex service did not provide readable quota windows. Usage remaining is unknown, not zero.")
	}
	return q, nil
}
