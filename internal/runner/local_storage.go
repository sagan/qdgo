package runner

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/sagan/qdgo/internal/cloudcookie"
)

const localStorageEnvKey = "LOCAL_STORAGE"

// parseLocalStorageEnv parses a JSON-encoded LOCAL_STORAGE env value into a
// hostname-keyed map of LocalStorageEntry. It accepts both CloudCookie's
// {updated_at, data} entry objects and flat {key: value} string maps.
func parseLocalStorageEnv(raw string) map[string]cloudcookie.LocalStorageEntry {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &rawMap); err != nil || len(rawMap) == 0 {
		return nil
	}
	out := make(map[string]cloudcookie.LocalStorageEntry, len(rawMap))
	for rawHost, rawVal := range rawMap {
		host := cloudcookie.NormalizeDomain(rawHost)
		if host == "" {
			continue
		}
		var entry cloudcookie.LocalStorageEntry
		if err := json.Unmarshal(rawVal, &entry); err == nil && entry.Data != nil {
			if len(entry.Data) > 0 {
				out[host] = entry
			}
			continue
		}
		var flat map[string]string
		if err := json.Unmarshal(rawVal, &flat); err == nil && len(flat) > 0 {
			out[host] = cloudcookie.LocalStorageEntry{
				Data: flat,
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cloneLocalStorageEntry(e cloudcookie.LocalStorageEntry) cloudcookie.LocalStorageEntry {
	dataCopy := make(map[string]string, len(e.Data))
	for k, v := range e.Data {
		dataCopy[k] = v
	}
	return cloudcookie.LocalStorageEntry{
		UpdatedAt: e.UpdatedAt,
		Data:      dataCopy,
	}
}

// mergeLocalStorageMaps merges base and override maps, with override taking precedence per hostname.
func mergeLocalStorageMaps(base, override map[string]cloudcookie.LocalStorageEntry) map[string]cloudcookie.LocalStorageEntry {
	if len(base) == 0 && len(override) == 0 {
		return nil
	}
	out := make(map[string]cloudcookie.LocalStorageEntry, len(base)+len(override))
	for rawHost, entry := range base {
		host := cloudcookie.NormalizeDomain(rawHost)
		if host == "" || len(entry.Data) == 0 {
			continue
		}
		out[host] = cloneLocalStorageEntry(entry)
	}
	for rawHost, entry := range override {
		host := cloudcookie.NormalizeDomain(rawHost)
		if host == "" || len(entry.Data) == 0 {
			continue
		}
		out[host] = cloneLocalStorageEntry(entry)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// buildLocalStorageInjectionScript builds a Page.addScriptToEvaluateOnNewDocument
// script that populates window.localStorage for matching hostnames before page scripts run.
func buildLocalStorageInjectionScript(entries map[string]cloudcookie.LocalStorageEntry) string {
	if len(entries) == 0 {
		return ""
	}
	payload := make(map[string]map[string]string, len(entries))
	for rawHost, entry := range entries {
		host := cloudcookie.NormalizeDomain(rawHost)
		if host == "" || len(entry.Data) == 0 {
			continue
		}
		payload[host] = entry.Data
	}
	if len(payload) == 0 {
		return ""
	}
	jsonBytes, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return fmt.Sprintf(`(() => {
  try {
    const map = %s;
    const host = String(window.location && window.location.hostname || '').toLowerCase().replace(/^\.+/, '');
    if (!host || !Object.prototype.hasOwnProperty.call(map, host)) return;
    const flag = '__qdgo_ls_injected:' + host;
    if (window.sessionStorage && window.sessionStorage.getItem(flag)) return;
    if (window.localStorage && window.localStorage.length === 0) {
      const data = map[host];
      if (data && typeof data === 'object') {
        for (const k of Object.keys(data)) {
          window.localStorage.setItem(k, String(data[k]));
        }
      }
    }
    if (window.sessionStorage) window.sessionStorage.setItem(flag, '1');
  } catch (_) {}
})();`, string(jsonBytes))
}

func extractOriginAndHost(rawURL string) (origin string, host string, ok bool) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", "", false
	}
	host = cloudcookie.NormalizeDomain(parsed.Hostname())
	if host == "" || parsed.Host == "" {
		return "", "", false
	}
	return scheme + "://" + strings.ToLower(parsed.Host), host, true
}

func localStorageDataEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || va != vb {
			return false
		}
	}
	return true
}
