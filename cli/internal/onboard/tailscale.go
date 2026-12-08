package onboard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// FleetTag is the Tailscale tag every fleet machine joins the tailnet with;
// the ACL policy lets only tagged machines reach the server.
const FleetTag = "tag:fleet"

// TailscaleAPI is the Tailscale API's base URL; tests point it elsewhere.
var TailscaleAPI = "https://api.tailscale.com"

// OAuthClient is a Tailscale OAuth client allowed to create auth keys
// (scope auth_keys, tag tag:fleet): stored as "id:secret".
type OAuthClient struct{ ID, Secret string }

// ParseOAuthClient reads "id:secret" (the form vex stores it in).
func ParseOAuthClient(s string) (OAuthClient, error) {
	id, secret, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok || id == "" || secret == "" {
		return OAuthClient{}, fmt.Errorf("a Tailscale OAuth client is id:secret")
	}
	return OAuthClient{id, secret}, nil
}

func (c OAuthClient) String() string { return c.ID + ":" + c.Secret }

// MintAuthKey creates a single-use, pre-approved auth key tagged FleetTag,
// valid for a day: enough to install one machine, useless after.
func MintAuthKey(client *http.Client, oc OAuthClient, description string) (string, error) {
	client, token, err := oauthToken(client, oc)
	if err != nil {
		return "", err
	}

	body, _ := json.Marshal(map[string]any{
		"description":   description,
		"expirySeconds": 86400,
		"capabilities": map[string]any{"devices": map[string]any{"create": map[string]any{
			"reusable": false, "ephemeral": false, "preauthorized": true, "tags": []string{FleetTag},
		}}},
	})
	req, _ := http.NewRequest("POST", TailscaleAPI+"/api/v2/tailnet/-/keys", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("tailscale: %w", err)
	}
	var key struct {
		Key string `json:"key"`
	}
	if err := decode(resp, &key); err != nil {
		return "", fmt.Errorf("tailscale auth key: %w", err)
	}
	if key.Key == "" {
		return "", fmt.Errorf("tailscale returned no key")
	}
	return key.Key, nil
}

// oauthToken trades an OAuth client for an API access token.
func oauthToken(client *http.Client, oc OAuthClient) (*http.Client, string, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	form := url.Values{"client_id": {oc.ID}, "client_secret": {oc.Secret}, "grant_type": {"client_credentials"}}
	resp, err := client.PostForm(TailscaleAPI+"/api/v2/oauth/token", form)
	if err != nil {
		return nil, "", fmt.Errorf("tailscale: %w", err)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := decode(resp, &tok); err != nil {
		return nil, "", fmt.Errorf("tailscale OAuth: %w", err)
	}
	return client, tok.AccessToken, nil
}

// DeleteDevices removes the tailnet's devices whose host name is hostname,
// so a machine that rejoins gets its name back (not hostname-1). It needs
// the OAuth client to have the devices:core write scope; it returns how
// many it removed.
func DeleteDevices(client *http.Client, oc OAuthClient, hostname string) (int, error) {
	client, token, err := oauthToken(client, oc)
	if err != nil {
		return 0, err
	}
	call := func(method, path string, v any) error {
		req, _ := http.NewRequest(method, TailscaleAPI+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("tailscale: %w", err)
		}
		if v == nil {
			v = &struct{}{}
			defer resp.Body.Close()
			if resp.StatusCode/100 != 2 {
				return decode(resp, v)
			}
			return nil
		}
		return decode(resp, v)
	}
	var list struct {
		Devices []struct {
			ID       string `json:"id"`
			Hostname string `json:"hostname"`
		} `json:"devices"`
	}
	if err := call("GET", "/api/v2/tailnet/-/devices", &list); err != nil {
		return 0, fmt.Errorf("listing devices: %w", err)
	}
	n := 0
	for _, d := range list.Devices {
		if d.Hostname != hostname {
			continue
		}
		if err := call("DELETE", "/api/v2/device/"+url.PathEscape(d.ID), nil); err != nil {
			return n, fmt.Errorf("removing %s: %w", hostname, err)
		}
		n++
	}
	return n, nil
}

func decode(resp *http.Response, v any) error {
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &e)
		if e.Message == "" {
			e.Message = strings.TrimSpace(string(data))
		}
		return fmt.Errorf("%s: %s", resp.Status, e.Message)
	}
	return json.Unmarshal(data, v)
}

// ACLPolicy is a Tailscale policy for the fleet: machines join tagged
// tag:fleet; fleet machines and admins reach the server's SSH, cache and
// hub; nothing else on the tailnet does. Admins paste it into the admin
// console (Access controls); owner is who may hand out the tag.
func ACLPolicy(owner, server string) string {
	return fmt.Sprintf(`{
  // Vex fleet: written by vex setup. Paste into Tailscale > Access controls.
  "tagOwners": {
    "tag:fleet": ["%s"]
  },
  "acls": [
    // You, from any of your devices, to everything.
    {"action": "accept", "src": ["%s"], "dst": ["*:*"]},
    // Fleet machines to each other: SSH, and the server's cache and hub.
    {"action": "accept", "src": ["tag:fleet"], "dst": ["tag:fleet:22,5000,5001"]}
  ],
  "ssh": [
    {"action": "accept", "src": ["%s"], "dst": ["tag:fleet"], "users": ["root", "autogroup:nonroot"]}
  ]
}
// The server is %s; every machine vex installs joins as tag:fleet.
`, owner, owner, owner, server)
}
