package monitoranalysis

import (
	"net/url"
	"regexp"
	"strings"
)

const (
	MAX_CMDLINE_LEN = 4096
	MAX_PATH_LEN    = 1024
)

var (
	// Sensitive flag prefixes (case-insensitive). A flag like --password=foo or
	// --token foo is redacted while preserving the flag name.
	sensitiveFlagPrefixes = []string{
		"--password",
		"--token",
		"--secret",
		"--api-key",
	}

	// Env-style assignment names that carry secrets (case-insensitive key match).
	sensitiveEnvSuffixes = []string{
		"_KEY",
		"_TOKEN",
		"_SECRET",
		"_PASSWORD",
	}

	// Query parameter names considered secret carriers.
	sensitiveQueryParam = regexp.MustCompile(`(?i)(token|key|password|secret)`)
)

func isSensitiveEnvAssignment(arg string) (string, string, bool) {
	// Match NAME=VALUE where NAME ends with sensitive suffix
	eq := strings.Index(arg, "=")
	if eq <= 0 {
		return "", "", false
	}
	name := arg[:eq]
	upper := strings.ToUpper(name)
	// Must look like an env-style identifier (letters/digits/underscore)
	if !regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`).MatchString(name) {
		return "", "", false
	}
	for _, suf := range sensitiveEnvSuffixes {
		if strings.HasSuffix(upper, suf) {
			return name, arg[eq+1:], true
		}
	}
	return "", "", false
}

func redactURLString(s string) (string, bool) {
	// Try to parse as URL; only redact http/https (and other schemes with userinfo/query).
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Host == "" {
		// Maybe it's a bare URL-like string without scheme; don't guess.
		return s, false
	}
	changed := false
	userinfoRedacted := false
	username := ""
	if u.User != nil {
		username = u.User.Username()
		_, hasPassword := u.User.Password()
		if hasPassword || username != "" {
			userinfoRedacted = true
			changed = true
		}
	}
	q := u.Query()
	queryChanged := false
	if len(q) > 0 {
		for k, vals := range q {
			if sensitiveQueryParam.MatchString(k) {
				redactedVals := make([]string, len(vals))
				for i := range vals {
					redactedVals[i] = "[REDACTED]"
				}
				q[k] = redactedVals
				queryChanged = true
			}
		}
		if queryChanged {
			u.RawQuery = encodeQueryPreserveStructure(q)
			changed = true
		}
	}
	if !changed {
		return s, false
	}

	// Build string manually when userinfo was redacted to avoid percent-encoding
	// the [REDACTED] marker (url.URL.String() escapes it).
	if userinfoRedacted {
		var b strings.Builder
		b.WriteString(u.Scheme)
		b.WriteString("://")
		if username != "" {
			b.WriteString(username)
			b.WriteString(":[REDACTED]@")
		} else {
			b.WriteString("[REDACTED]@")
		}
		b.WriteString(u.Host)
		// path/query/fragment
		path := u.EscapedPath()
		if path == "" {
			path = "/"
		}
		// preserve original path if it was present
		if u.RawPath != "" {
			b.WriteString(u.RawPath)
		} else {
			b.WriteString(path)
		}
		if u.RawQuery != "" {
			b.WriteString("?")
			b.WriteString(u.RawQuery)
		}
		if u.Fragment != "" {
			b.WriteString("#")
			b.WriteString(u.EscapedFragment())
		}
		return b.String(), true
	}

	// Only query changed; use String() but the [REDACTED] value will be encoded.
	// Replace encoded form back for readability/stable marker.
	out := u.String()
	out = strings.ReplaceAll(out, "%5BREDACTED%5D", "[REDACTED]")
	return out, true
}

func encodeQueryPreserveStructure(v url.Values) string {
	// Encode like url.Values.Encode() but keep [REDACTED] readable.
	enc := v.Encode()
	return strings.ReplaceAll(enc, "%5BREDACTED%5D", "[REDACTED]")
}

func redactArg(arg string) (string, bool) {
	// 1) Sensitive flag: --password=secret, --token=secret, --secret=..., --api-key=...
	lower := strings.ToLower(arg)
	for _, p := range sensitiveFlagPrefixes {
		if strings.HasPrefix(lower, p+"=") {
			// preserve flag name up to '='
			eq := strings.Index(arg, "=")
			return arg[:eq+1] + "[REDACTED]", true
		}
		if lower == p {
			// bare flag with value in next arg; caller handles pair. Mark as sensitive.
			return arg, true
		}
		// --password* catch-all (e.g. --password-file=foo, --tokenizer=... per spec literal *)
		if strings.HasPrefix(lower, p) {
			if eq := strings.Index(arg, "="); eq > 0 {
				return arg[:eq+1] + "[REDACTED]", true
			}
			// No '=': prefix-matched sensitive flag (e.g. --password-file). Preserve the
			// flag name; caller should treat this as consuming the next arg.
			return arg, true
		}
	}

	// 2) Env-style secret assignment
	if name, _, ok := isSensitiveEnvAssignment(arg); ok {
		return name + "=[REDACTED]", true
	}

	// 3) URL with userinfo or secret query params
	if strings.Contains(arg, "://") {
		if redacted, changed := redactURLString(arg); changed {
			return redacted, true
		}
	}

	return arg, false
}

// RedactCmdline redacts sensitive information from command line arguments.
// It preserves argv0 and non-sensitive args where possible, redacts secret
// carriers (sensitive flags, env-style secret assignments, URL userinfo and
// secret query params), and truncates the result to maxLen.
func RedactCmdline(args []string, maxLen int) (string, bool) {
	if maxLen <= 0 {
		maxLen = MAX_CMDLINE_LEN
	}
	redacted := false
	out := make([]string, 0, len(args))
	skipNext := false
	for i, arg := range args {
		if skipNext {
			skipNext = false
			out = append(out, "[REDACTED]")
			redacted = true
			continue
		}

		// Handle sensitive bare flag whose value is the next arg.
		// Includes exact matches (--token) and prefix-matched forms with no '='
		// (e.g. --password-file secret.txt). Conservatively redact the next arg.
		lower := strings.ToLower(arg)
		bareSensitive := false
		for _, p := range sensitiveFlagPrefixes {
			if lower == p {
				bareSensitive = true
				break
			}
			if strings.HasPrefix(lower, p) && !strings.Contains(arg, "=") {
				bareSensitive = true
				break
			}
		}
		if bareSensitive {
			out = append(out, arg)
			// Next arg is the secret value if present. Be conservative: if there is a
			// next arg, redact it as the value.
			if i+1 < len(args) {
				skipNext = true
			}
			redacted = true
			continue
		}

		ra, changed := redactArg(arg)
		if changed {
			redacted = true
		}
		out = append(out, ra)
	}

	// Join args with spaces, respecting maxLen
	var b strings.Builder
	for i, arg := range out {
		if i > 0 {
			if b.Len()+1 > maxLen {
				b.WriteString("...")
				return b.String(), true
			}
			b.WriteString(" ")
		}
		if b.Len()+len(arg) > maxLen {
			remaining := maxLen - b.Len()
			if remaining > 0 {
				b.WriteString(arg[:remaining])
			}
			b.WriteString("...")
			return b.String(), true
		}
		b.WriteString(arg)
	}

	return b.String(), redacted
}
