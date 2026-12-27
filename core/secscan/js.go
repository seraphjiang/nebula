package secscan

import (
	"regexp"
	"strings"
)

// Rule describes one check. The table of all rules (Rules) is also what the rules version is derived from.
type Rule struct {
	ID       string
	Severity Severity
	Category string
	Message  string
	Fix      string
	// ExtOnly rules apply to extension code (extensions/ and every extension scan) but not to the shell, which
	// legitimately owns those APIs (storage, shadow roots, the DOM it captures).
	ExtOnly bool
}

type jsRule struct {
	Rule
	re *regexp.Regexp
	// check can drop a match or change its severity; nil keeps every match.
	check func(src string, m []int) (keep bool, sev Severity)
}

const (
	protoNames  = `(?:Object|Array|Function|String|Number|Boolean|Symbol|JSON|Promise|Map|Set|WeakMap|WeakSet|Reflect|Proxy|Date|RegExp|Error|Math|Intl|BigInt|ArrayBuffer|Uint8Array)`
	nativeProto = `(?:Element|Document|DocumentFragment|Node|Event|EventTarget|MouseEvent|UIEvent|PointerEvent|DOMRect|DOMRectReadOnly|CSSStyleDeclaration|NodeList|MutationRecord|MutationObserver|HTMLDialogElement|HTMLElement|HTMLDocument|ShadowRoot|Navigator|UserActivation|Performance|Window)`
)

func sevIfNot(re *regexp.Regexp, window int, s Severity) func(string, []int) (bool, Severity) {
	return func(src string, m []int) (bool, Severity) {
		e := m[1] + window
		if e > len(src) {
			e = len(src)
		}
		if re.MatchString(src[m[0]:e]) {
			return true, s
		}
		return true, -1
	}
}

var (
	originCheck = regexp.MustCompile(`\.origin\b|\.source\b\s*[!=]==`)
	litAssign   = regexp.MustCompile(`^\s*=\s*(?:"[^"$\\]*"|'[^'$\\]*'|` + "`[^`$\\\\]*`" + `)\s*[;,)}\n]`)
)

// jsRules is the table for JavaScript and TypeScript text. Matches run on source with comments blanked.
var jsRules = []jsRule{
	{Rule: Rule{"JS-EVAL", High, "code-injection", "eval() runs a string as code", "Remove eval; parse data with JSON.parse or a real parser. The CSP of the shell refuses it only for new realms, not for this document.", false}, re: regexp.MustCompile(`(?:^|[^\w$.])(?:window\.|globalThis\.|self\.)?eval\s*\(`)},
	{Rule: Rule{"JS-FUNCTION", High, "code-injection", "Function constructor builds code from a string", "Remove new Function and constructor(\"...\") tricks; use plain functions.", false}, re: regexp.MustCompile(`new\s+Function\s*\(|(?:^|[^\w$.])Function\s*\(\s*["'` + "`" + `]|\.constructor\s*\(\s*["'` + "`" + `]|\bAsyncFunction\b|\bGeneratorFunction\b`)},
	{Rule: Rule{"JS-TIMER-STRING", High, "code-injection", "setTimeout/setInterval with a string argument is eval", "Pass a function.", false}, re: regexp.MustCompile(`\b(?:setTimeout|setInterval|setImmediate)\s*\(\s*["'` + "`" + `]`)},
	{Rule: Rule{"JS-IMPORT-REMOTE", Critical, "supply-chain", "import of a remote, data or blob module", "Bundle the code into the package; remote code can change after review and after signing.", false}, re: regexp.MustCompile(`\bimport\s*\(\s*["'` + "`" + `](?:https?:|//|data:|blob:|javascript:)|\bfrom\s*["'](?:https?:|//|data:|blob:)[^"']*["']|(?:^|[;\n}])\s*import\s*["'](?:https?:|//|data:|blob:)|\bimportScripts\s*\(`)},
	{Rule: Rule{"JS-IMPORT-DYNAMIC", Medium, "supply-chain", "dynamic import() of a computed specifier", "Use a literal relative path so the bundle lists everything it loads.", false}, re: regexp.MustCompile(`\bimport\s*\(\s*[^"'` + "`" + `\s)]`)},
	{Rule: Rule{"JS-HTML-SINK", Medium, "xss", "assignment to innerHTML/outerHTML or insertAdjacentHTML/dangerouslySetInnerHTML", "Build nodes with the framework or textContent; sanitise with the kit sanitizer when markup is required. Closed shadow roots do not stop markup the extension injects into itself, and the shell CSP allows inline script.", false}, re: regexp.MustCompile(`\.(?:innerHTML|outerHTML)\s*(?:\+|\|\|)?=[^=]|\binsertAdjacentHTML\s*\(|dangerouslySetInnerHTML|\.srcdoc\s*=|\bsetHTMLUnsafe\s*\(|\bparseFromString\s*\(|\bcreateContextualFragment\s*\(`),
		check: func(src string, m []int) (bool, Severity) {
			// A literal with no interpolation is not an injection (still discouraged): low.
			if m[1] <= len(src) && strings.Contains(src[m[0]:m[1]], "HTML") && litAssign.MatchString(src[m[0]+strings.LastIndex(src[m[0]:m[1]], "="):min(len(src), m[1]+200)]) {
				return true, Low
			}
			return true, -1
		}},
	{Rule: Rule{"JS-DOC-WRITE", High, "xss", "document.write/writeln", "Use DOM APIs.", false}, re: regexp.MustCompile(`\bdocument\s*\.\s*write(?:ln)?\s*\(`)},
	{Rule: Rule{"JS-COOKIE", High, "data-access", "document.cookie access", "Session cookies are HttpOnly; extensions never need cookies. Use ctx.storage or the extension KV.", true}, re: regexp.MustCompile(`\bdocument\s*\.\s*cookie\b|\bcookieStore\b`)},
	{Rule: Rule{"JS-STORAGE", Medium, "data-access", "localStorage/sessionStorage/indexedDB/Cache API are shared by the shell and every extension of the origin", "Use ctx.storage (per extension namespace) or the extension KV; origin storage can hold a bearer token (docs/ISOLATION.md limit 3).", true}, re: regexp.MustCompile(`\b(?:localStorage|sessionStorage|indexedDB|openDatabase)\b|\bcaches\s*\.\s*(?:open|match|keys)\b`)},
	{Rule: Rule{"JS-POSTMESSAGE-STAR", High, "xss", "postMessage with targetOrigin \"*\"", "Name the exact target origin.", false}, re: regexp.MustCompile(`\.postMessage\s*\([^;]*?,\s*["']\*["']`)},
	{Rule: Rule{"JS-POSTMESSAGE-NOORIGIN", Medium, "xss", "message listener that does not check event.origin", "Compare event.origin (and event.source) to the expected sender before using event.data.", false}, re: regexp.MustCompile(`addEventListener\s*\(\s*["']message["']|\bonmessage\s*=`),
		check: func(src string, m []int) (bool, Severity) {
			e := m[1] + 500
			if e > len(src) {
				e = len(src)
			}
			return !originCheck.MatchString(src[m[0]:e]), -1
		}},
	{Rule: Rule{"JS-FRAME-ESCAPE", Medium, "isolation", "window.top/parent/opener/frames access", "Extensions render in their shadow root; they have no reason to touch other windows.", true}, re: regexp.MustCompile(`\b(?:window|self|globalThis)\s*\.\s*(?:top|parent|opener|frames)\b|(?:^|[^\w$.])(?:top|parent)\s*\.\s*(?:document|location|postMessage|frames)\b`)},
	{Rule: Rule{"JS-NAVIGATE", Medium, "exfiltration", "navigation or window.open can carry data to another origin (CSP does not stop it)", "Use ctx.nav / relative links. Never put data in a URL you open.", true}, re: regexp.MustCompile(`\bwindow\s*\.\s*open\s*\(|(?:window|document|self|top)\s*\.\s*location\s*(?:\.\s*(?:href|assign|replace)\s*(?:=[^=]|\())|\blocation\s*\.\s*(?:assign|replace)\s*\(|\blocation\s*\.\s*href\s*=[^=]`)},
	{Rule: Rule{"JS-NET-ABSOLUTE", High, "exfiltration", "network call to an absolute or protocol-relative URL", "Only same-origin /v1 and /x/<id> are reachable (connect-src 'self'); an absolute URL is either dead code or an exfiltration attempt.", false}, re: regexp.MustCompile(`\b(?:fetch|sendBeacon|open|WebSocket|EventSource|Request|importScripts)\s*\(\s*(?:[A-Za-z_$][\w$.]*\s*,\s*)?["'` + "`" + `](?:https?:|wss?:|//)`)},
	{Rule: Rule{"JS-NET-DIRECT", Medium, "exfiltration", "direct network primitive (XMLHttpRequest, WebSocket, EventSource, sendBeacon)", "Use ctx.api.fetch / ctx.data; it enforces the allowed paths and carries the right credentials.", true}, re: regexp.MustCompile(`\bnew\s+(?:XMLHttpRequest|WebSocket|EventSource|WebTransport)\b|\bnavigator\s*\.\s*sendBeacon\b|\bsendBeacon\s*\(`)},
	{Rule: Rule{"JS-NET-FETCH", Low, "exfiltration", "global fetch instead of ctx.api.fetch", "Use ctx.api.fetch; the global fetch is subject to the same CSP but is not path checked.", true}, re: regexp.MustCompile(`(?:^|[^\w$.])(?:window\.|globalThis\.|self\.)?fetch\s*\(`)},
	{Rule: Rule{"JS-PROTO-POLLUTION", High, "prototype-pollution", "write to a built-in prototype or __proto__", "Built-ins are frozen by the shell, so this throws; remove it. Merge with Object.create(null) maps and a key denylist.", false}, re: regexp.MustCompile(`\b` + protoNames + `\s*\.\s*prototype\s*(?:\.\s*[\w$]+|\[[^\]]+\])\s*(?:\+|\|\||\?\?)?=[^=]|\b(?:defineProperty|defineProperties|setPrototypeOf|assign)\s*\(\s*` + protoNames + `\s*\.\s*prototype|\b` + protoNames + `\s*\.\s*prototype\s*=[^=]|\.\s*__proto__\s*=[^=]|\[\s*["']__proto__["']\s*\]\s*=[^=]|\b__(?:define|lookup)[GS]etter__\b`)},
	{Rule: Rule{"JS-PROTO-ACCESS", Low, "prototype-pollution", "__proto__ / constructor.prototype access (pollution gadget when keys come from data)", "Reject __proto__, constructor and prototype keys when copying untrusted objects.", false}, re: regexp.MustCompile(`\.\s*__proto__\b|\[\s*["']__proto__["']\s*\]|\.\s*constructor\s*\.\s*prototype\b|\bObject\s*\.\s*setPrototypeOf\s*\(`)},
	{Rule: Rule{"JS-DYNAMIC-ACCESS", High, "obfuscation", "dangerous API reached through a computed or string-keyed property (eval, Function, constructor, cookie, innerHTML ...)", "Write the plain property access; hiding the name is how a scanner and a reviewer are dodged.", false}, re: regexp.MustCompile(`\[\s*["'` + "`" + `](?:eval|Function|constructor|cookie|innerHTML|outerHTML|insertAdjacentHTML|localStorage|sessionStorage|__proto__|importScripts|serviceWorker|write|setTimeout|setInterval)["'` + "`" + `]\s*\]|\[\s*["'][a-zA-Z]{1,6}["']\s*\+\s*["'][a-zA-Z]{1,6}["']\s*\]`)},
	{Rule: Rule{"JS-COMPUTED-GLOBAL", Medium, "obfuscation", "property of the global object or document looked up with a computed key", "Use the named property. A computed key on window/globalThis/document hides which API is used.", false}, re: regexp.MustCompile(`\b(?:window|globalThis|self|document|top|parent)\s*\[\s*(?:[A-Za-z_$][\w$]*\s*[\]+(.]|["'` + "`" + `][^"'` + "`" + `\]]*["'` + "`" + `]\s*\+|\(|String\b)`)},
	{Rule: Rule{"JS-ROOT-CLIMB", High, "isolation", "climbs out of a shadow root (getRootNode, host.parentNode)", "A closed root only hides itself from outside code; code that holds any node inside it can walk up with getRootNode() or .host and read or change the parent tree (verified in Chromium for a root nested in a closed root). Never hand extension code a node of a tree it must not see; the real fix is iframe isolation (docs/SECURITY-SCANNING.md, H-1, H-9).", true}, re: regexp.MustCompile(`\.getRootNode\s*\(|\.host\s*\.\s*(?:parentNode|parentElement|getRootNode|ownerDocument)\b`)},
	{Rule: Rule{"JS-COMPOSED-PATH", Low, "isolation", "event.composedPath() lists the nodes of closed roots the event crossed", "Fine for an event inside your own root; never pass the result to code outside it.", true}, re: regexp.MustCompile(`\.composedPath\s*\(`)},
	{Rule: Rule{"JS-SERVICE-WORKER", High, "persistence", "service worker registration or use", "A service worker outlives the page and intercepts every request of the origin. Extensions must not register one.", false}, re: regexp.MustCompile(`\bserviceWorker\b|\bServiceWorker(?:Registration|Container)?\b`)},
	{Rule: Rule{"JS-WORKER", Medium, "isolation", "Worker or SharedWorker (a blob: worker is a new realm without the shell's frozen built-ins)", "Do heavy work in the WASM server part or the main thread; ask for a first-party worker service.", true}, re: regexp.MustCompile(`\bnew\s+(?:Shared)?Worker\s*\(|\bnew\s+Worklet\b|\.addModule\s*\(`)},
	{Rule: Rule{"JS-IMPORTMAP", High, "supply-chain", "import map creation or tampering", "Only the shell writes the import map; an extension that writes one can redirect preact or @nebula/ui.", true}, re: regexp.MustCompile(`importmap|import-map|\bHTMLScriptElement\s*\.\s*supports\b`)},
	{Rule: Rule{"JS-SCRIPT-INJECT", High, "code-injection", "creates script/iframe/object/embed/base elements", "Never add executable or navigable elements to the document.", true}, re: regexp.MustCompile(`createElement(?:NS)?\s*\([^)]*?["'](?:script|iframe|frame|object|embed|base|applet)["']|\.\s*(?:append|appendChild|prepend|insertBefore)\s*\(\s*(?:document\s*\.\s*createElement)`),
		check: func(src string, m []int) (bool, Severity) {
			if strings.Contains(src[m[0]:m[1]], "createElement") {
				return regexp.MustCompile(`["'](?:script|iframe|frame|object|embed|base|applet)["']`).MatchString(src[m[0]:m[1]]), -1
			}
			return false, -1
		}},
	{Rule: Rule{"JS-GLOBAL-STYLE", Low, "isolation", "adds a style or link element to the document (restyles the shell, R32-01 style exfiltration through url())", "Put styles in the extension root (web.styles).", true}, re: regexp.MustCompile(`document\s*\.\s*(?:head|documentElement|body)\s*\.\s*(?:append|appendChild|prepend|insertBefore)\s*\(|adoptedStyleSheets|\bnew\s+CSSStyleSheet\b|document\s*\.\s*styleSheets`)},
	{Rule: Rule{"JS-NATIVE-PATCH", High, "isolation", "patches a DOM or browser API that shell/native.ts captures or boot.js freezes", "Remove it. Replacing getComputedStyle, elementsFromPoint, MutationObserver, performance.now, Element.prototype.matches and similar tries to defeat the click-time checks of confirm and consent dialogs (R37, R38-01).", true}, re: regexp.MustCompile(`\b` + nativeProto + `\s*\.\s*prototype\s*(?:\.\s*[\w$]+|\[[^\]]+\])\s*=[^=]|\b(?:defineProperty|defineProperties)\s*\(\s*(?:` + nativeProto + `\s*\.\s*prototype|window|globalThis|self|document|performance|navigator|Element|Node|Event)\b|\b(?:window|globalThis|self)\s*\.\s*(?:MutationObserver|getComputedStyle|requestAnimationFrame|fetch|performance|DOMRect|Reflect|Object|Function)\s*=[^=]|\bperformance\s*\.\s*now\s*=[^=]|\bdocument\s*\.\s*(?:elementsFromPoint|elementFromPoint|querySelector|querySelectorAll|getElementById)\s*=[^=]|\bReflect\s*\.\s*apply\s*=[^=]|\battachShadow\s*=[^=]|\bsetPrototypeOf\s*\(\s*(?:window|document)\b`)},
	{Rule: Rule{"JS-SHELL-REACH", Medium, "isolation", "reaches for shell internals (shell dialogs, boot data, closed roots)", "Use the SDK services (ctx.ui.openDialog, ctx.page). Querying data-nebula-confirm/consent hosts is how R37 decoys start.", true}, re: regexp.MustCompile(`data-nebula-(?:confirm|consent|dialog|toplayer|topbar|shell)|__NEBULA__|\bclosedRoots\b|\bnebula\.(?:shell|internal)\b|\.attachShadow\s*\(|\bshadowRoot\b`)},
	{Rule: Rule{"JS-OBFUSCATION-IDENT", High, "obfuscation", "obfuscator-style identifiers (_0x1a2b)", "Ship readable or ordinarily minified code; reviewers and this scanner cannot judge obfuscated code.", false}, re: regexp.MustCompile(`\b_0x[0-9a-f]{4,6}\b`)},
	{Rule: Rule{"JS-OBFUSCATION-BLOB", Medium, "obfuscation", "long base64 or hex-escaped blob", "Ship assets as files listed in the package; decode nothing at runtime.", false}, re: regexp.MustCompile(`["'` + "`" + `][A-Za-z0-9+/]{240,}={0,2}["'` + "`" + `]|(?:\\x[0-9a-fA-F]{2}){24,}|(?:\\u[0-9a-fA-F]{4}){24,}`),
		check: func(src string, m []int) (bool, Severity) {
			a := m[0] - 40
			if a < 0 {
				a = 0
			}
			if strings.Contains(src[a:m[0]+1], "base64,") {
				return false, -1 // an inline image or font; data:text/javascript is caught by JS-DATA-URL
			}
			return true, -1
		}},
	{Rule: Rule{"JS-OBFUSCATION-DECODE", Medium, "obfuscation", "runtime decoding (atob, fromCharCode with many codes, unescape)", "Decode nothing at runtime; combined with eval/Function this is the classic loader.", false}, re: regexp.MustCompile(`\batob\s*\(|\bunescape\s*\(|String\s*\.\s*fromCharCode\s*\((?:\s*\d+\s*,){9,}|String\s*\.\s*fromCodePoint\s*\((?:\s*\d+\s*,){9,}`)},
	{Rule: Rule{"JS-DATA-URL", High, "code-injection", "data:/blob: URL carrying script or HTML", "Never load code from data: or blob: URLs.", false}, re: regexp.MustCompile(`data:(?:text/(?:javascript|html)|application/(?:javascript|x-javascript|xhtml\+xml)|image/svg\+xml;[^"']*<script)`)},
	{Rule: Rule{"JS-BLOB-URL", Low, "code-injection", "URL.createObjectURL (fine for a download, a blob: URL must never be imported or framed)", "Revoke the URL after use; never load code from it.", false}, re: regexp.MustCompile(`URL\s*\.\s*createObjectURL\s*\(`)},
	{Rule: Rule{"JS-WASM-DYNAMIC", Medium, "code-injection", "WebAssembly compiled in the page", "WebAssembly belongs in the server part (manifest server.wasm), where the host limits it.", true}, re: regexp.MustCompile(`\bWebAssembly\s*\.\s*(?:compile|instantiate|Module)\b`)},
	{Rule: Rule{"JS-DEBUGGER", Low, "hygiene", "debugger statement", "Remove it.", false}, re: regexp.MustCompile(`(?:^|[;{}\n])\s*debugger\s*;`)},
	{Rule: Rule{"JS-CLIPBOARD", Low, "data-access", "reads the clipboard or the user's media devices", "Needs a visible user action and should be declared in the description.", true}, re: regexp.MustCompile(`\bclipboard\s*\.\s*read(?:Text)?\s*\(|\bgetUserMedia\s*\(|\bgetDisplayMedia\s*\(|\bgeolocation\b`)},
}

// cssRules apply to .css files and to style text in bundles.
var cssRules = []jsRule{
	{Rule: Rule{"CSS-REMOTE-URL", Medium, "exfiltration", "CSS loads a remote URL (url(), @import): attribute-selector exfiltration needs exactly this", "Use only url(data:image/...) or package-relative files.", false}, re: regexp.MustCompile(`(?i)@import\s+(?:url\()?\s*["']?(?:https?:)?//|url\(\s*["']?(?:https?:)?//`)},
	{Rule: Rule{"CSS-IMPORT", Low, "supply-chain", "@import in a stylesheet", "Concatenate stylesheets at build time.", false}, re: regexp.MustCompile(`(?i)@import\b`)},
	{Rule: Rule{"CSS-SHELL-SELECTOR", Medium, "isolation", "stylesheet targets shell elements (data-nebula-*, body, html, :root outside the root)", "Style your own root only; the shell's dialogs and confirmations must stay visible and unobstructed.", true}, re: regexp.MustCompile(`\[data-nebula-[\w-]+|(?:^|[},\s])(?:body|html)\s*[{,]|pointer-events\s*:\s*none\s*!important|position\s*:\s*fixed[^}]*z-index\s*:\s*\d{6,}|z-index\s*:\s*2147483647`)},
}

// blankComments replaces // and /* */ comments by spaces (same offsets). Strings, template literals and
// regex literals are not parsed fully: a ' or " string ends at a newline, which limits the damage of a regex literal
// that contains a quote.
func blankComments(s string) string {
	b := []byte(s)
	n := len(b)
	i := 0
	blank := func(a, z int) {
		for k := a; k < z && k < n; k++ {
			if b[k] != '\n' {
				b[k] = ' '
			}
		}
	}
	for i < n {
		c := b[i]
		switch {
		case c == '/' && i+1 < n && b[i+1] == '/':
			j := i
			for j < n && b[j] != '\n' {
				j++
			}
			// keep sourceMappingURL and license pragmas visible to nothing: blank all
			blank(i, j)
			i = j
		case c == '/' && i+1 < n && b[i+1] == '*':
			j := i + 2
			for j+1 < n && !(b[j] == '*' && b[j+1] == '/') {
				j++
			}
			j += 2
			blank(i, j)
			i = j
		case c == '"' || c == '\'':
			j := i + 1
			for j < n && b[j] != c && b[j] != '\n' {
				if b[j] == '\\' {
					j++
				}
				j++
			}
			i = j + 1
		case c == '`':
			j := i + 1
			depth := 0
			for j < n {
				if b[j] == '\\' {
					j += 2
					continue
				}
				if b[j] == '$' && j+1 < n && b[j+1] == '{' {
					depth++
					j += 2
					continue
				}
				if b[j] == '}' && depth > 0 {
					depth--
				}
				if b[j] == '`' && depth == 0 {
					break
				}
				j++
			}
			i = j + 1
		default:
			i++
		}
	}
	return string(b)
}

// scanJS applies the JavaScript rules to one file. ext tells whether ExtOnly rules apply.
func scanJS(path, src string, ext bool) []Finding {
	clean := blankComments(src)
	var out []Finding
	for _, r := range jsRules {
		if r.ExtOnly && !ext {
			continue
		}
		out = append(out, applyRegex(r, path, clean, src)...)
	}
	return out
}

func scanCSS(path, src string, ext bool) []Finding {
	var out []Finding
	clean := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllStringFunc(src, func(m string) string { return strings.Repeat(" ", len(m)) })
	for _, r := range cssRules {
		if r.ExtOnly && !ext {
			continue
		}
		out = append(out, applyRegex(r, path, clean, src)...)
	}
	return out
}

func applyRegex(r jsRule, path, clean, orig string) []Finding {
	var out []Finding
	seen := map[string]int{}
	for _, m := range r.re.FindAllStringIndex(clean, 400) {
		sev := r.Severity
		if r.check != nil {
			keep, s := r.check(clean, m)
			if !keep {
				continue
			}
			if s >= 0 {
				sev = s
			}
		}
		line, col := lineCol(orig, m[0])
		sn := snippetAt(orig, m[0], m[1])
		fp := fingerprint(r.ID, path, sn)
		if seen[fp] >= 3 { // minified bundles repeat the same call hundreds of times: keep a few, count the rest
			seen[fp]++
			continue
		}
		seen[fp]++
		out = append(out, Finding{Rule: r.ID, Severity: sev, Category: r.Category, File: path, Line: line, Column: col, Message: r.Message, Fix: r.Fix, Snippet: sn, Fingerprint: fp})
	}
	return out
}
