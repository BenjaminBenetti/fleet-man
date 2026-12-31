// Values that look secret are not shown. The daemon is to do this before
// anything reaches the window; this is the same rule, for what slips through.
// Every rule takes time in proportion to the text and no more: each starts at
// the beginning of a word, and the parts that can grow have an end.

/** The same length for every value: it says nothing about what is hidden. */
export const HIDDEN = "••••••";

const WORDS = new Set(["pass", "password", "passwd", "passphrase", "pwd", "secret", "secrets", "token", "authorization", "cookie", "cookies", "credential", "credentials", "apikey", "jwt", "otp", "cvv", "cvc", "signature", "sessionid"]);
const PAIRS = new Set(["api key", "access key", "private key", "signing key", "encryption key", "secret key", "session id", "card number", "auth key", "license key", "account key", "master key"]);
/** What is only told about a secret: `token_type`, `token_count`. */
const ABOUT = new Set(["count", "type", "usage", "limit", "length", "expires", "expiry", "ttl"]);

const wordsOf = (name: string): string[] => name.slice(-200).replace(/([a-z0-9])([A-Z])/g, "$1 $2").toLowerCase().split(/[^a-z0-9]+/).filter(Boolean);
/** Whether a name is one of something secret: `http.request.header.authorization`,
 * but not `gen_ai.usage.input_tokens`. */
export function secretName(name: string): boolean {
  const words = wordsOf(name);
  return !ABOUT.has(words[words.length - 1] ?? "") && words.some((w, i) => WORDS.has(w) || PAIRS.has(`${w} ${words[i + 1] ?? ""}`));
}

// A text without any of this has nothing to hide: most lines end here.
const HINT = new RegExp([
  ...[...WORDS].filter((w) => !w.endsWith("s") || w === "pass"), ...[...PAIRS].map((p) => p.replace(" ", "[-_ .]?")), "bearer ", "basic ", "identified by",
  "eyJ", "\\b[srp]k[-_]", "\\bgh[pousr]_", "github_pat_", "glpat-", "npm_", "xox[abeprs]-", "A[KS]IA", "AIza", "hooks\\.slack\\.com", "api/webhooks/", "PRIVATE KEY", "://[^\\s/]{0,200}@", "://[^\\s:]{0,200}:[^\\s@]{1,400}@",
].join("|"), "i");

/** A value: in quotes, in quotes of a text within a text, or up to the next sign that ends one. */
const QUOTED = `"(?:[^"\\\\]|\\\\.)*(?:"|$)|'(?:[^'\\\\]|\\\\.)*(?:'|$)|\\\\{1,8}["'][^"']*(?:["']|$)`;
const VALUE = `(?:${QUOTED}|[^\\s,;&"'\\\\}\\])]+)`;
const START = "(?<![\\w.-])", GIVES = `\\\\{0,8}["']?\\s{0,8}[=:]\\s{0,8}`;
/** All of what follows is secret, however many words it has. */
const WHOLE = new RegExp(`${START}((?:[\\w.-]{0,80}[-_.])?(?:authorization|cookies?)${GIVES})(${QUOTED}|[^\\r\\n"'\\\\]+)`, "gi");
const PAIR = new RegExp(`${START}((?:(?:api|access|private|secret|signing|encryption|auth|license|account|master|session|card) )?[\\w.-]{1,200})(${GIVES})(${VALUE})`, "gi");
const FLAG = new RegExp(`(?<!\\S)(--?[\\w-]{1,60})(\\s{1,4})(?!-)(${VALUE})`, "g");
const SQL = new RegExp(`\\b((?:password|identified\\s{1,4}by(?:\\s{1,4}password)?)\\s{1,8})('[^']*(?:'|$)|"[^"]*(?:"|$))`, "gi");
const SCHEME = /\b(bearer|basic|apikey|digest)(\s{1,8})(?<![\w-])([\w.~+/=-]{6,})/gi;
const KEYS: RegExp[] = [
  /-----BEGIN [A-Z ]{0,40}PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]{0,40}PRIVATE KEY-----|$)/g,
  /(?<![\w-])eyJ[\w-]{5,}\.[\w-]{5,}(?:\.[\w-]*)?/g,
  /(?<![\w-])(?:[srp]k[-_][\w-]{16,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_\w{20,}|glpat-[\w-]{16,}|npm_[A-Za-z0-9]{20,}|xox[abeprs]-[\w-]{10,}|A[KS]IA[0-9A-Z]{16}|AIza[\w-]{30,})/g,
];
const HOOK = /(hooks\.slack\.com\/(?:services|workflows|triggers)\/|\/api\/webhooks\/)[\w/-]+/gi;
const CARD = /(?<![\w-])[3-6]\d{3}(?:[ -]?\d{4}){2}[ -]?\d{3,4}(?![\w-])/g;

const PLAIN = /^(?:true|false|null|none|nil|undefined)$/i;
/** The value hidden, within the quotes it had. */
function hidden(value: string): string {
  const open = /^\\*["']/.exec(value)?.[0] ?? "";
  return open ? `${open}${HIDDEN}${value.length > open.length && value.endsWith(open) ? open : ""}` : HIDDEN;
}

/** `text` with what looks secret hidden. */
export function maskText(text: string): string {
  if (!HINT.test(text)) return cards(text);
  let out = text;
  for (const rule of KEYS) out = out.replace(rule, HIDDEN);
  out = links(out).replace(HOOK, `$1${HIDDEN}`);
  out = out.replace(WHOLE, (_, name: string, value: string) => name + hidden(value.trimEnd()) + value.slice(value.trimEnd().length));
  out = out.replace(SCHEME, (all, how: string, gap: string, value: string) => (/[\d=]/.test(value) || value.length > 20 || how.toLowerCase() === "bearer" ? `${how}${gap}${HIDDEN}` : all));
  out = out.replace(SQL, (_, what: string, value: string) => what + hidden(value));
  out = out.replace(FLAG, (all, name: string, gap: string, value: string) => (secretName(name) ? name + gap + hidden(value) : all));
  out = out.replace(PAIR, (all, name: string, gives: string, value: string) => {
    // "pass: 12, fail: 3" counts tests.
    if (!secretName(name) || PLAIN.test(value) || value.includes(HIDDEN) || (/^pass$/i.test(name) && /^\d{1,5}$/.test(value))) return all;
    return name + gives + hidden(value);
  });
  return cards(out);
}
const cards = (text: string) => text.replace(CARD, (n) => (luhn(n) ? HIDDEN : n));

/** Passwords in addresses: postgres://user:password@host, also one with @ or / in it. */
function links(text: string): string {
  let out = "", from = 0;
  for (let at = text.indexOf("://"); at >= 0; at = text.indexOf("://", at + 3)) {
    if (at < from) continue;
    const rest = /^[^\s"'<>`\\]{1,2000}/.exec(text.slice(at + 3, at + 2003))?.[0] ?? "", colon = rest.indexOf(":"), way = rest.search(/[/?#]/);
    if (colon < 0 || (way >= 0 && way < colon)) continue;
    // A port, and an @ further on.
    if (/^\d{1,5}(?:[/?#]|$)/.test(rest.slice(colon + 1))) continue;
    let end = -1;
    for (let i = rest.lastIndexOf("@"); i > colon; i = rest.lastIndexOf("@", i - 1)) if (/^(?:[\w.-]+|\[[\da-f:]+\])(?::\d+)?(?:[/?#,;)]|$)/i.test(rest.slice(i + 1, i + 300))) { end = i; break; }
    if (end < 0) continue;
    out += text.slice(from, at + 3 + colon + 1) + HIDDEN;
    from = at + 3 + end;
  }
  return out + text.slice(from);
}

/** An attribute's value, hidden when its name or the value itself looks secret. */
export const maskValue = (name: string, value: string): string => (value && secretName(name) ? HIDDEN : maskText(value));

/** The check digit of card numbers, which other long numbers rarely have. */
function luhn(text: string): boolean {
  const digits = text.replace(/\D/g, "");
  let sum = 0;
  for (let i = 0; i < digits.length; i++) {
    const d = Number(digits[digits.length - 1 - i]);
    sum += i % 2 ? (d * 2 > 9 ? d * 2 - 9 : d * 2) : d;
  }
  return sum % 10 === 0;
}
