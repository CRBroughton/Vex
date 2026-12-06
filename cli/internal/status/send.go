package status

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

// Reporter sends this machine's report to the hub: right away when
// something changes (it looks every Poll), and every Heartbeat otherwise,
// so the hub can tell a quiet machine from a dead one.
type Reporter struct {
	Host      string
	URL       string // hub base URL, e.g. http://server:5001
	Signer    *Signer
	Poll      time.Duration
	Heartbeat time.Duration
	Collect   func(host string) *Report
	Client    *http.Client
	Log       *log.Logger
}

// Send signs and posts one report.
func (r *Reporter) Send(rep *Report) error {
	body, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	sig, err := r.Signer.Sign(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, strings.TrimSuffix(r.URL, "/")+"/v1/report", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Vex-Signature", sig)
	client := r.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("hub said %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	return nil
}

// fingerprint is a report without the fields that change every time.
func fingerprint(rep *Report) string {
	c := *rep
	c.Time, c.Uptime = time.Time{}, 0
	b, _ := json.Marshal(c)
	return string(b)
}

// Run reports until ctx ends. Errors are logged when they change, so a
// hub outage is one line, and the next report goes out as soon as the
// hub is back.
func (r *Reporter) Run(ctx context.Context) {
	collect := r.Collect
	if collect == nil {
		collect = Collect
	}
	var lastSent time.Time
	lastPrint, lastErr := "", ""
	t := time.NewTicker(r.Poll)
	defer t.Stop()
	for {
		rep := collect(r.Host)
		fp := fingerprint(rep)
		if fp != lastPrint || time.Since(lastSent) >= r.Heartbeat {
			msg := ""
			if err := r.Send(rep); err != nil {
				msg = err.Error()
			} else {
				lastSent, lastPrint = time.Now(), fp
			}
			if msg != lastErr {
				if msg != "" {
					r.Log.Printf("reporting to %s: %s", r.URL, msg)
				} else {
					r.Log.Printf("reporting to %s", r.URL)
				}
				lastErr = msg
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
