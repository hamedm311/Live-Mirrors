// Package client talks to the daemon's admin API over its unix socket.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

type Client struct{ hc *http.Client }

func New(socket string) *Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}
	return &Client{hc: &http.Client{Transport: tr, Timeout: 5 * time.Minute}}
}

// APIError is a non-2xx answer of the daemon.
type APIError struct {
	Status int
	Msg    string
	Detail string
}

func (e *APIError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("%s\n%s", e.Msg, e.Detail)
	}
	return e.Msg
}

// Do sends body as JSON and decodes the answer into out (if non-nil).
// With raw != nil the response body is copied there instead.
func (c *Client) Do(ctx context.Context, method, path string, body, out any, raw io.Writer) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://livemirror"+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("can not reach the livemirror daemon (is it running? are you root?): %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var eb struct {
			Error  string `json:"error"`
			Detail string `json:"detail"`
		}
		b, _ := io.ReadAll(resp.Body)
		if json.Unmarshal(b, &eb) != nil || eb.Error == "" {
			eb.Error = fmt.Sprintf("HTTP %d: %s", resp.StatusCode, bytes.TrimSpace(b))
		}
		return &APIError{Status: resp.StatusCode, Msg: eb.Error, Detail: eb.Detail}
	}
	if raw != nil {
		_, err = io.Copy(raw, resp.Body)
		return err
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}
