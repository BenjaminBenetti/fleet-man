package appview

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/BenjaminBenetti/fleet-man/internal/redact"
	"github.com/charmbracelet/x/ansi"
)

// Only selected fields leave discovery. These rules additionally scrub
// credentials that applications put in free text, especially their logs.
const hidden = "••••••"

var (
	secretWords = []string{
		"pass", "password", "passwd", "passphrase", "pwd", "requirepass",
		"secret", "secrets", "token", "authorization", "cookie", "cookies",
		"credential", "credentials", "apikey", "jwt", "otp", "cvv", "cvc",
		"signature", "sessionid", "auth", "authz", "passcode", "clientsecret",
		"accesstoken", "refreshtoken", "authtoken", "privatekey", "signingkey",
	}
	camelRE    = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	acronymRE  = regexp.MustCompile(`([A-Z])([A-Z][a-z])`)
	pemRE      = regexp.MustCompile(`(?i)-----(BEGIN|END) [A-Z0-9 ]{0,40}PRIVATE KEY-----`)
	keyRE      = regexp.MustCompile(`\b(?:eyJ[\w-]{5,}\.[\w-]{5,}(?:\.[\w-]*)?|[srp]k[-_][\w-]{16,}|gh[pousr]_\w{20,}|github_pat_\w{20,}|glpat-[\w-]{16,}|npm_\w{20,}|xox[abeprs]-[\w-]{10,}|A[KS]IA[0-9A-Z]{16}|AIza[\w-]{30,})`)
	webhookRE  = regexp.MustCompile(`(?i)(hooks\.slack\.com/(?:services|workflows|triggers)/|/api/webhooks/)[\w/-]+`)
	userinfoRE = regexp.MustCompile(`://[^\s:"'<>\\/?#@]*(?::[^\s"'<>\\]*)?@`)
	portPathRE = regexp.MustCompile(`^\d{1,5}[/#?]`)
	cardRE     = regexp.MustCompile(`\b[3-6]\d{3}(?:[ -]?\d{4}){2}[ -]?\d{3,4}\b`)

	// Locate the name first. Consuming arbitrary values before deciding
	// whether to mask them would skip nested keys and query parameters.
	assignmentRE = regexp.MustCompile(`(?i)((?:(?:api|access|private|secret|signing|encryption|auth|license|account|master|session|card) )?(?:[\w.-]|\\u[0-9a-f]{4})+(?:\[[\w.-]+\])?)\\*["']?[ \t\n]*[:=][ \t\n]*`)
	optionRE     = regexp.MustCompile(`(?i)(--?[\w-]+|\b(?:password|identified[ \t]+by(?:[ \t]+password)?|bearer|basic|apikey|digest))[ \t]+`)
)

// Ordinary logs, in particular timestamps and URLs with many colons, need
// no field parsing unless a credential name or scheme occurs.
func hasSecretHint(text string) bool {
	s := strings.ToLower(text)
	for _, word := range secretWords {
		if strings.Contains(s, word) {
			return true
		}
	}
	for _, word := range []string{"key", "session", "card", "identified", "bearer", "basic", "digest",
		"\\u", "db.", "http.", "url.", "env", "argv", "command_", "process.", "messaging.", "exception.", "rpc.", "otel."} {
		if strings.Contains(s, word) {
			return true
		}
	}
	return false
}

func secretName(name string) bool {
	name = acronymRE.ReplaceAllString(name, "$1 $2")
	words := strings.FieldsFunc(strings.ToLower(camelRE.ReplaceAllString(name, "$1 $2")), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
	if len(words) == 0 {
		return false
	}
	switch words[len(words)-1] {
	case "count", "type", "usage", "limit", "length", "expires", "expiry", "ttl":
		return false
	}
	for i, w := range words {
		if slices.Contains(secretWords, w) {
			return true
		}
		if i > 0 {
			switch words[i-1] + " " + w {
			case "api key", "access key", "private key", "signing key", "encryption key", "secret key", "session id", "card number", "auth key", "license key", "account key", "master key":
				return true
			}
		}
	}
	return false
}

// A key may occupy many timestamped lines. Never expose an interior line
// simply because the BEGIN marker was in an earlier Docker frame.
func maskPrivateKeys(text string, inside bool) (string, bool) {
	if !inside && !strings.Contains(text, "-----") {
		return text, false
	}
	var b strings.Builder
	start := 0
	for _, m := range pemRE.FindAllStringSubmatchIndex(text, -1) {
		if strings.EqualFold(text[m[2]:m[3]], "BEGIN") {
			if !inside {
				b.WriteString(text[start:m[0]])
				b.WriteString(hidden)
			}
			inside = true
		} else if inside {
			start, inside = m[1], false
		}
	}
	if !inside {
		b.WriteString(text[start:])
	}
	return b.String(), inside
}

func maskText(text string) string {
	text, _ = maskPrivateKeys(plainText(text), false)
	return maskValues(text)
}

func plainText(text string) string {
	text = strings.ToValidUTF8(text, "\ufffd")
	if strings.ContainsRune(text, '\x1b') {
		text = ansi.Strip(text)
	}
	return strings.Map(func(r rune) rune {
		if r != '\t' && r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)) {
			return -1
		}
		return r
	}, text)
}

func maskValues(text string) string {
	text = redact.EnvText(text)
	if keyRE.MatchString(text) {
		text = keyRE.ReplaceAllString(text, hidden)
	}
	if strings.Contains(text, "://") && strings.Contains(text, "@") {
		text = userinfoRE.ReplaceAllStringFunc(text, func(s string) string {
			user, pass, ok := strings.Cut(s[3:], ":")
			if !ok {
				return "://" + hidden + "@"
			}
			if portPathRE.MatchString(pass) { // e.g. localhost:3000/@vite/client
				return s
			}
			return "://" + user + ":" + hidden + "@"
		})
	}
	if strings.Contains(text, "/") && webhookRE.MatchString(text) {
		text = webhookRE.ReplaceAllString(text, "$1"+hidden)
	}
	if hasSecretHint(text) {
		if strings.ContainsAny(text, "=:") {
			text = maskPairs(text, assignmentRE)
		}
		if strings.ContainsAny(text, " \t") {
			text = maskPairs(text, optionRE)
		}
	}
	if cardRE.MatchString(text) {
		text = cardRE.ReplaceAllStringFunc(text, maskCard)
	}
	return text
}

// A quoted value may itself be inside escaped JSON. In "..." a close
// follows an even number of slashes. In \"...\" the count is 1, 5, 9, ...
func quotedSecret(s string) (value, open, close string) {
	t := strings.TrimLeft(s, `\`)
	if t == "" || t[0] != '"' && t[0] != '\'' {
		return "", "", ""
	}
	open = s[:len(s)-len(t)+1]
	slashes := 0
	for i := len(open); i < len(s); i++ {
		if s[i] == t[0] && (slashes+1)%(2*len(open)) == len(open) {
			return s[:i+1], open, open
		}
		if s[i] == '\\' {
			slashes++
		} else {
			slashes = 0
		}
	}
	return s, open, ""
}

// Structured fields also turn up as key=value text and as escaped JSON.
// Decode just the name for classification, preserving the original log.
func fieldName(key string) string {
	if strings.Contains(key, "\\u") {
		var decoded string
		if json.Unmarshal([]byte("\""+key+"\""), &decoded) == nil {
			return decoded
		}
	}
	return key
}

func pendingSecret(text string) bool {
	text = strings.TrimRight(text, " \t")
	if !strings.HasSuffix(text, ":") {
		return false
	}
	fields := assignmentRE.FindAllStringSubmatchIndex(text, -1)
	if len(fields) == 0 {
		return false
	}
	m := fields[len(fields)-1]
	return m[1] == len(text) && privateAttribute(fieldName(text[m[2]:m[3]]))
}

func maskPairs(text string, rule *regexp.Regexp) string {
	var b strings.Builder
	from := 0
	for _, m := range rule.FindAllStringSubmatchIndex(text, -1) {
		if m[0] < from || m[1] == len(text) {
			continue
		}
		key := fieldName(text[m[2]:m[3]])
		name := strings.ToLower(key)
		scheme := rule == optionRE && !strings.HasPrefix(name, "-")
		if !scheme && !privateAttribute(key) {
			continue
		}
		rest := text[m[1]:]
		value, open, close := quotedSecret(rest)
		switch {
		case value != "":
			// In argv="worker" --flag value, the first quote closes
			// one argument. Keep the rest of the command private too.
			if processValues(name) {
				tail := rest[len(value):]
				next := strings.TrimLeft(tail, " \t")
				if next != tail && next != "" && !strings.ContainsAny(next[:1], ",}]\n") {
					value, _, _ = strings.Cut(rest, "\n")
				}
			}
		case rest[0] == '[' || rest[0] == '{':
			// Headers commonly have a list of values. On a truncated
			// object or list, keep the entire remainder private.
			value = rest
			open, close = "\"", "\""
			var raw json.RawMessage
			if json.NewDecoder(strings.NewReader(rest)).Decode(&raw) == nil {
				value = rest[:len(raw)]
			}
		default:
			end := " \t\n,;&\"'}])"
			if processValues(name) {
				end = "\n"
			} else if name == "auth" || strings.HasSuffix(name, "authorization") || strings.HasSuffix(name, "cookie") || strings.HasSuffix(name, "cookies") {
				end = "\n\"'"
			}
			value = rest
			if n := strings.IndexAny(rest, end); n >= 0 {
				value = rest[:n]
			}
			if value == "" || scheme && (name == "password" || strings.HasPrefix(name, "identified")) {
				continue
			}
			if scheme && name != "bearer" && len(value) <= 20 && !strings.ContainsAny(value, "0123456789=") {
				continue
			}
			switch strings.ToLower(value) {
			case "true", "false", "null", "none", "nil", "undefined":
				continue
			}
			if name == "pass" && strings.HasPrefix(rest[len(value):], ", fail:") && strings.Trim(value, "0123456789") == "" {
				continue // test counts: pass: 12, fail: 3
			}
		}
		b.WriteString(text[from:m[1]])
		b.WriteString(open + hidden + close)
		from = m[1] + len(value)
	}
	if from == 0 {
		return text
	}
	b.WriteString(text[from:])
	return b.String()
}

// Check the Luhn digit so ordinary order numbers needn't be hidden.
func maskCard(s string) string {
	sum, double := 0, false
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == ' ' || s[i] == '-' {
			continue
		}
		d := int(s[i] - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	if sum%10 == 0 {
		return hidden
	}
	return s
}

// MaskedText scrubs free text from the discovery helper before including
// it in an agent's answer. It uses the same limits and rules as OTLP.
func MaskedText(text string) string { return telemetryText(text) }
