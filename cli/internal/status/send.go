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

	// HubKeys are the hub's public keys (authorized_keys lines): actions
	// it signs with one are run. None: actions are never run.
	HubKeys [][]byte
	// StateFile keeps the newest action run, so none runs twice; "": in memory only.
	StateFile string
	// Exec runs an action; nil: Execute.
	Exec func(Action) (output string, then func(), err error)
	// Deployer deploys what the hub names; nil: comin deploys.
	Deployer *Deployer
	acts     actions
}

func (r *Reporter) client() *http.Client {
	if r.Client != nil {
		return r.Client
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// Send signs and posts one report.
func (r *Reporter) Send(rep *Report) error {
	rep.ActionsVerified = len(r.HubKeys) > 0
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
	resp, err := r.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("hub said %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	if resp.StatusCode == http.StatusOK {
		reply, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return err
		}
		if err := r.handleReply(reply, resp.Header.Get("X-Vex-Signature")); err != nil {
			r.logf("%v", err)
		}
	}
	return nil
}

// fingerprint is a report without the fields that change every time.
func fingerprint(rep *Report) string {
	c := *rep
	c.Time, c.Uptime, c.Health = time.Time{}, 0, nil // health moves all the time: it goes with the heartbeat
	b, _ := json.Marshal(c)
	return string(b)
}

// Run reports until ctx ends. Errors are logged when they change, so a
// hub outage is one line, and the next report goes out as soon as the
// hub is back.
func (r *Reporter) Run(ctx context.Context) {
	collect := r.Collect
	if collect == nil {
		collect = func(host string) *Report { return CollectWith(host, r.Deployer) }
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

func (r *Reporter) logf(format string, args ...any) {
	if r.Log != nil {
		r.Log.Printf(format, args...)
	}
}
