// Package kv parses UniFi key=value config text (mgmt_cfg / system_cfg), a port of
// parse_kv() from uhg/config.py. Lines that are empty, start with '#', or contain no
// '=' are skipped; the key/value are split on the first '=' and trimmed.
package kv

import "strings"

func Parse(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out
}
