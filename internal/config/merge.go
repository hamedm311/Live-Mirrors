package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
)

// sharedSections are the parts of the configuration that a node takes over
// from its primary server. Everything else belongs to one machine: paths,
// addresses, the panel, tokens.
var sharedSections = []string{"queue", "download", "disk", "request_log"}

// Shared returns the settings another server may start with, sizes in bytes.
func Shared(c Config) []byte {
	b, _ := json.Marshal(map[string]any{
		"queue": c.Queue,
		"download": map[string]any{
			"user_agent": c.Download.UserAgent, "connect_timeout": c.Download.ConnectTimeout,
			"header_timeout": c.Download.HeaderTimeout, "stall_timeout": c.Download.StallTimeout,
			"max_bandwidth": int64(c.Download.MaxBandwidth),
		},
		"disk": map[string]any{
			"min_free": int64(c.Disk.MinFree), "min_free_percent": c.Disk.MinFreePercent,
			"max_reserve": int64(c.Disk.MaxReserve), "check_interval": c.Disk.CheckInterval, "evict_min_age": c.Disk.EvictMinAge,
		},
		"request_log": c.RequestLog,
	})
	return b
}

// Merge writes shared settings into the config file at path and reports
// whether anything changed. The file stays as it is when the result would be
// invalid.
func Merge(path string, settings []byte) (bool, error) {
	before, err := Load(path)
	if err != nil {
		return false, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	var file, in map[string]any
	if err := decodeNumbers(raw, &file); err != nil {
		return false, err
	}
	if err := decodeNumbers(settings, &in); err != nil {
		return false, fmt.Errorf("settings: %w", err)
	}
	for _, name := range sharedSections {
		src, ok := in[name].(map[string]any)
		if !ok {
			continue
		}
		dst, ok := file[name].(map[string]any)
		if !ok {
			dst = map[string]any{}
			file[name] = dst
		}
		for k, v := range src {
			dst[k] = v
		}
	}
	out, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return false, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.json")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(out, '\n'))
	if err = errors.Join(err, tmp.Chmod(st.Mode().Perm())); err == nil {
		if sys, ok := st.Sys().(*syscall.Stat_t); ok {
			err = tmp.Chown(int(sys.Uid), int(sys.Gid))
		}
	}
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return false, err
	}
	after, err := Load(tmp.Name())
	if err != nil {
		return false, err
	}
	if reflect.DeepEqual(before, after) {
		return false, nil
	}
	return true, os.Rename(tmp.Name(), path)
}

func decodeNumbers(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber() // keep them as they are written
	return dec.Decode(v)
}
