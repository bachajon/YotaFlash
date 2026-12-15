package wicanjob

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client talks to a WiCAN Pro's HTTP API (firmware with the script engine's
// flash bindings, meatpiHQ/meatpi-components#18) at one network address.
type Client struct {
	Base string // e.g. http://192.168.0.10
	HTTP *http.Client
	// Silence is how long Follow waits for a WiCAN that stopped answering
	// before it gives up following (0: two minutes). The run goes on either way.
	Silence time.Duration
}

// NewClient returns a client for an address, adding http:// where it is missing.
func NewClient(address string) *Client {
	a := strings.TrimRight(strings.TrimSpace(address), "/")
	if !strings.Contains(a, "://") {
		a = "http://" + a
	}
	return &Client{Base: a, HTTP: &http.Client{Timeout: 2 * time.Minute}}
}

// Status is GET /api/scripts/status.
type Status struct {
	Lock     string `json:"lock"`
	Running  bool   `json:"running"`
	Async    bool   `json:"async"`
	Run      int    `json:"run"`
	Phase    string `json:"phase"`
	Progress struct {
		Done  int `json:"done"`
		Total int `json:"total"`
	} `json:"progress"`
	ECUState       string `json:"ecu_state"`
	Commit         string `json:"commit"`
	AbortRequested bool   `json:"abort_requested"`
	Prompt         *struct {
		Text    string `json:"text"`
		Choices string `json:"choices"`
	} `json:"prompt"`
	Result *struct {
		Run   int    `json:"run"`
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	} `json:"result"`
	Log []struct {
		N   int    `json:"n"`
		MS  int64  `json:"ms"`
		Msg string `json:"msg"`
	} `json:"log"`
	Next         int    `json:"next"`
	AllowReflash *bool  `json:"allow_reflash"`
	Output       string `json:"output"`
}

// HTTPError is a reply the WiCAN gave with an error status: the request
// arrived and was refused (unlike a link error, after which it may have run).
type HTTPError struct {
	Code int
	Msg  string
}

func (e *HTTPError) Error() string { return e.Msg }

// Scripts is GET /api/scripts.
type Scripts struct {
	Enabled      bool `json:"enabled"`
	Busy         bool `json:"busy"`
	MaxRuntimeMS int  `json:"max_runtime_ms"`
}

// do sends a request to the WiCAN.
func (c *Client) do(ctx context.Context, method, path string, body []byte, ctype string, out any) error {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+path, rd)
	if err != nil {
		return err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return &HTTPError{Code: resp.StatusCode, Msg: fmt.Sprintf("%s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(data)))}
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("%s %s: %w", method, path, err)
		}
	}
	return nil
}

func (c *Client) postJSON(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPost, path, body, "application/json", out)
}

// pathQuery is ?path= for the filesystem routes. The WiCAN takes the value as
// sent (httpd_query_key_value does not decode it), so '/' stays literal.
func pathQuery(path string) string {
	return "?path=" + strings.ReplaceAll(url.QueryEscape(path), "%2F", "/")
}

// Mkdir creates an SD-card folder and its parents.
func (c *Client) Mkdir(ctx context.Context, path string) error {
	return c.do(ctx, http.MethodPost, "/api/fs/mkdir"+pathQuery(path), nil, "", nil)
}

// Upload writes a file (streamed to the card, replaced atomically).
func (c *Client) Upload(ctx context.Context, path string, data []byte) error {
	return c.do(ctx, http.MethodPost, "/api/fs/upload"+pathQuery(path), data, "application/octet-stream", nil)
}

// Download reads a file from the card, refusing one longer than limit bytes.
// It allows five minutes whatever the client's timeout: 2 MiB over a weak
// WiFi link takes a while.
func (c *Client) Download(ctx context.Context, path string, limit int) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/api/fs/download"+pathQuery(path), nil)
	if err != nil {
		return nil, err
	}
	hc := *c.HTTP
	hc.Timeout = 5 * time.Minute
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, &HTTPError{Code: resp.StatusCode, Msg: fmt.Sprintf("GET %s: %s: %s", path, resp.Status, strings.TrimSpace(string(data[:min(len(data), 200)])))}
	}
	if len(data) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, limit)
	}
	return data, nil
}

// Scripts reads the script engine's state and limits.
func (c *Client) Scripts(ctx context.Context) (Scripts, error) {
	var s Scripts
	return s, c.do(ctx, http.MethodGet, "/api/scripts", nil, "", &s)
}

// Status reads the last async run, with the log lines after since.
func (c *Client) Status(ctx context.Context, since int) (Status, error) {
	var s Status
	return s, c.do(ctx, http.MethodGet, fmt.Sprintf("/api/scripts/status?since=%d", since), nil, "", &s)
}

// Run starts the script at path asynchronously and returns its run number.
func (c *Client) Run(ctx context.Context, path string, params map[string]any) (int, error) {
	var r struct {
		OK  bool `json:"ok"`
		Run int  `json:"run"`
	}
	err := c.postJSON(ctx, "/api/scripts/run", map[string]any{"path": path, "async": true, "params": params}, &r)
	if err == nil && (!r.OK || r.Run == 0) {
		err = fmt.Errorf("the WiCAN did not start the run")
	}
	return r.Run, err
}

// Answer answers the run's open prompt.
func (c *Client) Answer(ctx context.Context, value string) error {
	return c.postJSON(ctx, "/api/scripts/answer", map[string]any{"value": value}, nil)
}

// Stop kills the run, or after its commit asks it to stop; it reports
// which (abort is true for a request after the commit).
func (c *Client) Stop(ctx context.Context) (abort bool, err error) {
	var r struct {
		AbortRequested bool `json:"abort_requested"`
	}
	err = c.postJSON(ctx, "/api/scripts/stop", map[string]any{}, &r)
	return r.AbortRequested, err
}

// Release leaves a failed flash's lock.
func (c *Client) Release(ctx context.Context) error {
	return c.postJSON(ctx, "/api/scripts/release", map[string]any{"ack": true}, nil)
}

// Result is how a followed run ended, or where it stood when following stopped.
type Result struct {
	OK       bool
	Error    string
	Lock     string // the lock afterwards
	ECU      string // the ECU state the script last reported
	Phase    string
	Progress [2]int
	Log      []string
}

// Next is the script's "next: <step> [<part>]" line, if it logged one.
func (r Result) Next() (step, part string) {
	for i := len(r.Log) - 1; i >= 0; i-- {
		if rest, ok := strings.CutPrefix(r.Log[i], "next: "); ok {
			step, part, _ = strings.Cut(rest, " ")
			return step, part
		}
	}
	return "", ""
}

// Written reports a run whose last part was written and verified ("done: ").
func (r Result) Written() bool {
	for _, l := range r.Log {
		if strings.HasPrefix(l, "done: ") {
			return true
		}
	}
	return false
}

// FullError is the script's whole last error: the result keeps about 145
// characters, the log has it in pieces ("error: ", then "  " lines).
func (r Result) FullError() string {
	for i := len(r.Log) - 1; i >= 0; i-- {
		if rest, ok := strings.CutPrefix(r.Log[i], "error: "); ok {
			msg := rest
			for _, l := range r.Log[i+1:] {
				more, ok := strings.CutPrefix(l, "  ")
				if !ok {
					break
				}
				msg += more
			}
			return msg
		}
	}
	return r.Error
}

// ErrNoAnswer, from Follow's ask, leaves the prompt unanswered: the run was
// stopped, and the WiCAN abandons its question.
var ErrNoAnswer = errors.New("no answer: the run was stopped")

// pollTimeout bounds one status poll or answer, so a dead link is noticed.
const pollTimeout = 8 * time.Second

// Follow polls the run until it ends, passing each new log line to logf, each
// status to show, and each prompt of this run to ask, whose answer it posts.
// since is the log cursor to start from (a status's Next before the run, so
// older lines are skipped; 0 reads what the WiCAN still holds). It returns an
// error when the WiCAN has not answered for two minutes (Silence), restarted, or shows
// another run: the run may then still go on, and the caller must say so. How
// the run ended is in Result. ctx ends following only, never the run.
func (c *Client) Follow(ctx context.Context, run, since int, every time.Duration, logf func(string), show func(Status), ask func(text, choices string) (string, error)) (Result, error) {
	var res Result
	answered := ""
	if since > 0 {
		since--
	}
	started, lastOK, lastNote := time.Now(), time.Now(), time.Now()
	silence := c.Silence
	if silence <= 0 {
		silence = 2 * time.Minute
	}
	for {
		pctx, cancel := context.WithTimeout(ctx, pollTimeout)
		s, err := c.Status(pctx, since)
		cancel()
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			if time.Since(lastOK) > silence {
				return res, fmt.Errorf("no answer from the WiCAN for %s: %w", time.Since(lastOK).Round(time.Second), err)
			}
			if time.Since(lastNote) > 10*time.Second {
				logf(fmt.Sprintf("(no answer from the WiCAN for %s)", time.Since(lastOK).Round(time.Second)))
				lastNote = time.Now()
			}
		case s.Next <= since:
			// the log cursor went back: the WiCAN restarted, and the run with it
			res.Lock, res.ECU = s.Lock, s.ECUState
			return res, fmt.Errorf("the WiCAN restarted (lock %s, ECU %s)", s.Lock, s.ECUState)
		default:
			lastOK = time.Now()
			// the runner takes the run over a moment after the 202
			if s.Run != run && s.Run < run && time.Since(started) < 10*time.Second {
				break
			}
			if s.Run != run {
				res.Lock, res.ECU = s.Lock, s.ECUState
				return res, fmt.Errorf("run %d is gone (the WiCAN shows run %d, lock %s)", run, s.Run, s.Lock)
			}
			// the log first: a status's phase and progress are newer than its lines
			for _, l := range s.Log {
				logf(l.Msg)
				res.Log = append(res.Log, l.Msg)
			}
			if show != nil && s.Running {
				show(s)
			}
			if since = s.Next - 1; since < 0 {
				since = 0
			}
			res.Lock, res.ECU, res.Phase = s.Lock, s.ECUState, s.Phase
			res.Progress = [2]int{s.Progress.Done, s.Progress.Total}
			if s.Result != nil && s.Result.Run == run && !s.Running {
				res.OK, res.Error = s.Result.OK, s.Result.Error
				return res, nil
			}
			if s.Prompt != nil && ask != nil && s.Prompt.Text != answered {
				answer, err := ask(s.Prompt.Text, s.Prompt.Choices)
				if errors.Is(err, ErrNoAnswer) {
					answered = s.Prompt.Text
					break
				}
				if err != nil {
					return res, err
				}
				for try := 0; ; try++ {
					// A write hold can outlive this run (Stop, restart, another
					// operator). Never deliver its authorization to a newer run.
					if s.Prompt.Text == DryRunReady {
						checkCtx, checkCancel := context.WithTimeout(ctx, pollTimeout)
						live, checkErr := c.Status(checkCtx, since)
						checkCancel()
						if checkErr != nil {
							return res, fmt.Errorf("check run before write authorization: %w", checkErr)
						}
						if live.Run != run {
							return res, fmt.Errorf("run %d changed to %d during write confirmation", run, live.Run)
						}
						if !live.Running || live.Prompt == nil || live.Prompt.Text != DryRunReady || live.Prompt.Choices != s.Prompt.Choices {
							err = nil // the next poll reports how the run ended
							break
						}
					}
					actx, cancel := context.WithTimeout(ctx, pollTimeout)
					err = c.Answer(actx, answer)
					cancel()
					var he *HTTPError
					if err == nil || errors.As(err, &he) && he.Code == 409 || try == 5 || ctx.Err() != nil {
						break
					}
					time.Sleep(time.Second)
				}
				var he *HTTPError
				if err != nil && !(errors.As(err, &he) && he.Code == 409) {
					return res, err
				}
				answered = s.Prompt.Text // a 409: the prompt closed; the next status shows why
			}
		}
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-time.After(every):
		}
	}
}
