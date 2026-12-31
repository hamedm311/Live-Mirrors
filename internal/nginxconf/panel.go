package nginxconf

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"text/template"

	"livemirror/internal/model"
)

// PanelFile is the server block of the panel domain inside SitesDir. The
// leading underscore keeps it apart from mirror files (IDs never start
// with one).
const PanelFile = "_panel.conf"

type panelData struct {
	model.PanelSite
	Socket      string
	AcmeRoot    string
	AccessLog   string
	ErrorLog    string
	ListenHTTP  []string
	ListenHTTPS []string
	TLS         bool
	NoIP        bool // a mirror answers on the IP, never the panel
}

var panelTmpl = template.Must(template.New("panel").Parse(`# Managed by LiveMirror. DO NOT EDIT: regenerated from the LiveMirror database.
# admin panel: {{.Domain}} -> unix:{{.Socket}}
# change with: livemirror panel domain

server {
{{- range .ListenHTTP}}
    listen {{.}};
{{- end}}
    server_name {{.Domain}};
    server_tokens off;
    access_log "{{.AccessLog}}";
    error_log  "{{.ErrorLog}}" warn;

    # certbot --webroot challenges (issuance and renewal).
    location ^~ /.well-known/acme-challenge/ {
        root "{{.AcmeRoot}}";
        default_type text/plain;
        try_files $uri =404;
    }

    location / {
{{- if .TLS}}
        return 301 https://$host$request_uri;
{{- else}}
        # The panel is never served over plain HTTP.
        return 404;
{{- end}}
    }
}
{{- if .TLS}}

server {
{{- range .ListenHTTPS}}
    listen {{.}} ssl;
{{- end}}
    server_name {{.Domain}};
    server_tokens off;

    ssl_certificate     "{{.TLSCert}}";
    ssl_certificate_key "{{.TLSKey}}";
    ssl_protocols       TLSv1.2 TLSv1.3;
    ssl_session_cache   shared:livemirror_tls:10m;
    ssl_session_timeout 1h;

    access_log "{{.AccessLog}}";
    error_log  "{{.ErrorLog}}" warn;

    add_header Strict-Transport-Security "max-age=31536000" always;
    client_max_body_size 1m;
{{- if .NoIP}}

    # Requests to the IP address belong to a mirror. They only end up here
    # when that mirror has no certificate and so no HTTPS.
    if ($host ~ "^([0-9.]+|\[.*\])$") {
        return 404;
    }
{{- end}}

    location / {
        proxy_pass http://unix:{{.Socket}};
        proxy_http_version 1.1;
        proxy_set_header Connection "";
        proxy_set_header Host $host;
        # The daemon trusts this header only on the proxy socket.
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For "";
        proxy_set_header X-Forwarded-Proto https;
        proxy_connect_timeout 5s;
        proxy_read_timeout 300s;
        proxy_buffering off;
    }
}
{{- end}}
`))

// RenderPanel produces the server blocks of the panel domain. With noIP they
// do not show the panel to requests made to an IP address.
func RenderPanel(s Settings, p model.PanelSite, noIP bool) ([]byte, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	if err := p.Normalize(); err != nil {
		return nil, err
	}
	if p.Domain == "" {
		return nil, errors.New("panel domain is empty")
	}
	if s.PanelSocket == "" || !safePathRe.MatchString(s.PanelSocket) {
		return nil, fmt.Errorf("panel proxy socket is not configured (panel.proxy_socket): %q", s.PanelSocket)
	}
	d := panelData{
		PanelSite:   p,
		Socket:      s.PanelSocket,
		AcmeRoot:    s.AcmeRoot,
		AccessLog:   filepath.Join(s.LogDir, "livemirror-panel.access.log"),
		ErrorLog:    filepath.Join(s.LogDir, "livemirror-panel.error.log"),
		ListenHTTP:  s.ListenHTTP,
		ListenHTTPS: s.ListenHTTPS,
		NoIP:        noIP,
		TLS:         p.TLSCert != "" && len(s.ListenHTTPS) > 0,
	}
	var buf bytes.Buffer
	if err := panelTmpl.Execute(&buf, d); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
