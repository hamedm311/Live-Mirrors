package node

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// client is the primary's end of the channel to one node.
type client struct {
	hc   *http.Client
	base string
}

func newClient(ca *CA, nodeID, ip string, port int) *client {
	tr := &http.Transport{
		TLSClientConfig:       ca.clientTLS(nodeID),
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   copyWorkers + 1,
		ExpectContinueTimeout: 5 * time.Second,
	}
	return &client{hc: &http.Client{Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		base: "https://" + net.JoinHostPort(ip, strconv.Itoa(port))}
}

func (c *client) close() { c.hc.CloseIdleConnections() }

func (c *client) do(ctx context.Context, timeout time.Duration, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	return c.send(req, out)
}

func (c *client) send(req *http.Request, out any) error {
	resp, err := c.hc.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the URL, which only repeats the address
		}
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		ce := &channelError{Status: resp.StatusCode}
		if json.Unmarshal(b, ce) != nil || ce.Msg == "" {
			ce.Msg = fmt.Sprintf("the node answered HTTP %d", resp.StatusCode)
		}
		return ce
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

func (c *client) status(ctx context.Context) (*Status, error) {
	var s Status
	if err := c.do(ctx, 20*time.Second, http.MethodGet, "/v1/status", nil, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func (c *client) putCertificate(ctx context.Context, mirror string, cert Certificate) error {
	return c.do(ctx, time.Minute, http.MethodPut, "/v1/certificates/"+url.PathEscape(mirror), cert, nil)
}

func (c *client) putState(ctx context.Context, d Desired) error {
	return c.do(ctx, 3*time.Minute, http.MethodPut, "/v1/state", d, nil)
}

func (c *client) putTokens(ctx context.Context, t map[string]Token) error {
	return c.do(ctx, 30*time.Second, http.MethodPut, "/v1/tokens", t, nil)
}

func (c *client) update(ctx context.Context, version string) error {
	return c.do(ctx, time.Minute, http.MethodPost, "/v1/update", updateRequest{Version: version}, nil)
}

func (c *client) detach(ctx context.Context) error {
	return c.do(ctx, time.Minute, http.MethodPost, "/v1/detach", nil, nil)
}

// renew gives the node a new certificate for a new key of its own.
func (c *client) renew(ctx context.Context, ca *CA, nodeID string) error {
	var csr csrAnswer
	if err := c.do(ctx, 30*time.Second, http.MethodPost, "/v1/identity/request", nil, &csr); err != nil {
		return err
	}
	cert, err := ca.SignNode([]byte(csr.CSR), nodeID)
	if err != nil {
		return err
	}
	return c.do(ctx, 30*time.Second, http.MethodPut, "/v1/identity", identityRequest{Cert: string(cert)}, nil)
}

func (c *client) missing(ctx context.Context, mirror string, files []FileInfo) ([]int, error) {
	var out missingAnswer
	err := c.do(ctx, time.Minute, http.MethodPost, "/v1/files/missing", missingRequest{Mirror: mirror, Files: files}, &out)
	return out.Want, err
}

// putFile streams a file. Its checksum is computed on the way and follows
// the content, so the file is read once.
func (c *client) putFile(ctx context.Context, mirror string, info FileInfo, body io.Reader) error {
	meta, err := json.Marshal(info)
	if err != nil {
		return err
	}
	h := sha256.New()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.base+"/v1/files", nil)
	if err != nil {
		return err
	}
	src := io.TeeReader(io.LimitReader(body, info.Size), h)
	req.Trailer = http.Header{trailerSum: nil}
	req.Body = io.NopCloser(readerFunc(func(p []byte) (int, error) {
		n, err := src.Read(p)
		if err == io.EOF {
			req.Trailer.Set(trailerSum, hex.EncodeToString(h.Sum(nil)))
		}
		return n, err
	}))
	req.ContentLength = -1
	// A node without room for the file says so before the content is sent.
	req.Header.Set("Expect", "100-continue")
	req.Header.Set(headerMirror, mirror)
	req.Header.Set(headerFile, base64.StdEncoding.EncodeToString(meta))
	return c.send(req, nil)
}
