package main

import "regexp"

const (
	brandName         = "Tab" + "Agent"
	brandLower        = "tab" + "agent"
	brandDomain       = "tabagent" + ".dev"
	canonicalBrandURL = "https://www." + brandDomain
)

type forbiddenPattern struct {
	rule    string
	message string
	re      *regexp.Regexp
}

func mustPattern(rule, message, expr string) forbiddenPattern {
	return forbiddenPattern{
		rule:    rule,
		message: message,
		re:      regexp.MustCompile(expr),
	}
}

func buildForbiddenPatterns() []forbiddenPattern {
	return []forbiddenPattern{
		mustPattern(
			"private-domain",
			"matches a forbidden private domain",
			brandLower+`\.`+"com"+`\.`+"cn",
		),
		mustPattern(
			"private-domain",
			"matches a private network URL",
			`https?://`+`[A-Za-z0-9.-]+`+`\.`+`(?:internal|intranet|corp|lan)\b`,
		),
		mustPattern(
			"local-host-path",
			"matches a local host absolute path",
			`(?:`+"/"+"Users/"+`|`+"/"+"home/"+`|`+"/"+"private/var/folders/"+`|`+"/"+"var/folders/"+`)[A-Za-z0-9._-]+`,
		),
		mustPattern(
			"local-host-path",
			"matches a Windows host absolute path",
			`[A-Za-z]:\\`+"Users"+`\\`+`[A-Za-z0-9._\\-]+`,
		),
		mustPattern(
			"internal-id",
			"matches an internal contract or ticket identifier",
			`\b(?:`+"PS"+`|`+"AUTH"+`|`+"TC"+`|`+"WATCH"+`|`+"ISSUE"+`)-`+`[A-Z0-9-]*[0-9][A-Z0-9-]*\b`,
		),
		mustPattern(
			"commercial-term",
			"matches a commercial product term",
			`(?i)\b`+brandLower+`[-_ ]?(?:pro|enterprise|cloud|team|teams|platform)\b`,
		),
		mustPattern(
			"commercial-term",
			"matches a commercial offering term",
			`(?i)\b(?:pro|enterprise|commercial)[-_ ](?:edition|plan|tier)\b`,
		),
		mustPattern(
			"private-leakage",
			"matches a forbidden transport leakage term",
			`(?i)`+"web"+"rtc",
		),
		mustPattern(
			"private-leakage",
			"matches a forbidden shared secret field",
			`(?i)`+"turn"+"_"+"shared"+"_"+"secret",
		),
		mustPattern(
			"sync-reference",
			"matches a private synchronization reference",
			`(?i)\b(?:`+"sync"+`[-_ ]?`+"origin"+`|`+"private"+`[-_ ]?`+"sync"+`|`+"internal"+`[-_ ]?`+"sync"+`|`+"source"+`[-_ ]?`+"sync"+`)\b`,
		),
		mustPattern(
			"sync-reference",
			"matches a private synchronization reference",
			`(?i)\bsync\s+from\s+`+brandLower+`\b`,
		),
		mustPattern(
			"relay-token",
			"matches a private relay identifier",
			`(?i)(?:^|[^A-Za-z0-9])`+"07"+"c2"+`(?:$|[^A-Za-z0-9])`,
		),
		mustPattern(
			"secret-prefix",
			"matches a credential or token prefix",
			`\b`+"s"+"k-"+`[A-Za-z0-9_-]{16,}`,
		),
		mustPattern(
			"secret-prefix",
			"matches a credential or token prefix",
			`\b`+"gh"+"p_"+`[A-Za-z0-9]{20,}`,
		),
		mustPattern(
			"secret-prefix",
			"matches a credential or token prefix",
			`\b`+"github"+"_"+"pat"+`_`+`[A-Za-z0-9_]{20,}`,
		),
		mustPattern(
			"secret-prefix",
			"matches a credential or token prefix",
			`\b`+"AK"+"IA"+`[0-9A-Z]{16}\b`,
		),
		mustPattern(
			"secret-prefix",
			"matches a credential or token prefix",
			`\b`+"xo"+"x"+`[baprs]-[A-Za-z0-9-]{10,}`,
		),
		mustPattern(
			"secret-prefix",
			"matches a credential or token prefix",
			`\b`+"AI"+"za"+`[0-9A-Za-z_-]{20,}`,
		),
		mustPattern(
			"secret-prefix",
			"matches a private key block marker",
			"-----BEGIN "+`[A-Z ]*`+"PRIVATE KEY-----",
		),
	}
}

var forbiddenPatterns = buildForbiddenPatterns()
