package main

import (
	"strconv"
	"strings"
	"unicode"

	"holyarrs-tv-proxy-go/internal/server"
)

type outcome int

const (
	outcomeRun outcome = iota
	outcomeHelp
	outcomeInvalid
)

// options is what serve.py's parser yields. It is never formatted: it holds the upstream URL.
type options struct {
	upstream string
	listen   string
	port     int
	hosts    []string
	cfg      server.Config // server.Wire of the last --upstream
}

// The texts are Python 3.13 argparse's for serve.py with prog "holyarrs-tv-proxy-go" at 80
// columns. None of them carries an argv byte.
const (
	usageText = "usage: holyarrs-tv-proxy-go [-h] --upstream UPSTREAM --listen LISTEN\n" +
		"                            --port PORT [--allow-host HOST:PORT]\n"
	helpText = usageText + "\nRun proxy.py on a chosen address, answering only to the named Host headers.\n\n" +
		"options:\n" +
		"  -h, --help            show this help message and exit\n" +
		"  --upstream UPSTREAM   HolyArrs base URL\n" +
		"  --listen LISTEN       address to bind\n" +
		"  --port PORT\n" +
		"  --allow-host HOST:PORT\n" +
		"                        extra Host header to accept; loopback is always\n" +
		"                        accepted\n"
	invalidText = "Invalid arguments. See --help. A key is never accepted as an argument.\n"
)

type action int

const (
	actUnknown action = iota
	actUpstream
	actListen
	actPort
	actAllowHost
	actHelp
)

var optionActions = map[string]action{
	"--upstream": actUpstream, "--listen": actListen, "--port": actPort, "--allow-host": actAllowHost,
	"-h": actHelp, "--help": actHelp,
}

// optional is argparse's option tuple: the action, the option string as matched, the
// separator and the explicit argument (nil when the arg string had none).
type optional struct {
	act      action
	str, sep string
	explicit *string
}

// classify is argparse's _parse_optional for this parser (allow_abbrev=False, prefix "-").
// ok is false for an argument ("A").
func classify(a string) (optional, bool) {
	if a == "" || a[0] != '-' {
		return optional{}, false
	}
	if act, ok := optionActions[a]; ok {
		return optional{act: act, str: a}, true
	}
	if a == "-" {
		return optional{}, false
	}
	if prefix, rest, found := strings.Cut(a, "="); found {
		if act, ok := optionActions[prefix]; ok {
			return optional{act: act, str: prefix, sep: "=", explicit: &rest}, true
		}
	}
	if a[1] != '-' && strings.HasPrefix(a, "-h") {
		rest := a[2:]
		return optional{act: actHelp, str: "-h", explicit: &rest}, true
	}
	if negativeNumber(a) || strings.Contains(a, " ") {
		return optional{}, false
	}
	return optional{act: actUnknown, str: a}, true
}

// negativeNumber is re.match(r'^-\d+$|^-\d*\.\d+$') on a str: \d is any Unicode decimal
// digit and $ also matches before one trailing newline.
func negativeNumber(a string) bool {
	body := a[1:]
	if negativeBody(body) {
		return true
	}
	trimmed, cut := strings.CutSuffix(body, "\n")
	return cut && negativeBody(trimmed)
}

func negativeBody(b string) bool {
	whole, frac, dot := strings.Cut(b, ".")
	if !dot {
		return b != "" && allDigits(b)
	}
	return allDigits(whole) && frac != "" && allDigits(frac)
}

func allDigits(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

type taken struct {
	act   action
	value string
}

// parseArgs is serve.py's parser: argparse's left-to-right consumption, where each option's
// value is converted (and may fail) as it is consumed, --help exits as soon as it is
// consumed, and missing required options or leftover arguments fail only at the end.
// key is handed to server.Wire, which validates --upstream; it is not called here.
func parseArgs(args []string, key func() string) (options, outcome) {
	opts := make([]*optional, len(args))
	for i, a := range args {
		if a == "--" { // every later string is an argument
			break
		}
		if o, ok := classify(a); ok {
			opts[i] = &o
		}
	}
	var o options
	o.hosts = []string{}
	var seenUp, seenListen, seenPort, extras bool
	i := 0
	for i < len(args) {
		t := opts[i]
		if t == nil {
			extras = true
			i++
			continue
		}
		if t.act == actUnknown {
			extras = true
			i++
			continue
		}
		var acts []taken
		cur := *t
		stop := i + 1
	consume:
		for {
			takesValue := cur.act != actHelp
			switch {
			case cur.explicit != nil && !takesValue && cur.str[1] != '-' && *cur.explicit != "":
				e := *cur.explicit
				if cur.sep != "" || e[0] == '-' {
					return options{}, outcomeInvalid
				}
				acts = append(acts, taken{act: actHelp})
				if e[0] != 'h' {
					extras = true
					break consume
				}
				e = e[1:]
				cur = optional{act: actHelp, str: "-h"}
				switch {
				case e == "":
				case e[0] == '=':
					rest := e[1:]
					cur.sep, cur.explicit = "=", &rest
				default:
					cur.explicit = &e
				}
			case cur.explicit != nil && takesValue:
				acts = append(acts, taken{act: cur.act, value: *cur.explicit})
				break consume
			case cur.explicit != nil:
				return options{}, outcomeInvalid // "ignored explicit argument"
			case takesValue:
				if i+1 >= len(args) || opts[i+1] != nil || args[i+1] == "--" {
					return options{}, outcomeInvalid // "expected one argument"
				}
				acts = append(acts, taken{act: cur.act, value: args[i+1]})
				stop = i + 2
				break consume
			default:
				acts = append(acts, taken{act: actHelp})
				break consume
			}
		}
		for _, a := range acts {
			switch a.act {
			case actHelp:
				return options{}, outcomeHelp
			case actUpstream:
				cfg, err := server.Wire(a.value, key)
				if err != nil {
					return options{}, outcomeInvalid
				}
				o.upstream, o.cfg, seenUp = a.value, cfg, true
			case actListen:
				o.listen, seenListen = a.value, true
			case actPort:
				p, ok := pyPort(a.value)
				if !ok {
					return options{}, outcomeInvalid
				}
				o.port, seenPort = p, true
			case actAllowHost:
				o.hosts = append(o.hosts, a.value)
			}
		}
		i = stop
	}
	if !seenUp || !seenListen || !seenPort || extras {
		return options{}, outcomeInvalid
	}
	return o, outcomeRun
}

// pyPort is int(value) followed by the choices=range(65536) check.
func pyPort(value string) (int, bool) {
	// _PyUnicode_TransformDecimalAndSpaceToASCII: non-ASCII spaces become ' ', non-ASCII
	// decimal digits their ASCII digit; any other non-ASCII rune makes the string invalid.
	var b strings.Builder
	for _, r := range value {
		switch {
		case r < 0x80:
			b.WriteRune(r)
		case pySpace(r):
			b.WriteByte(' ')
		case unicode.IsDigit(r):
			b.WriteByte(byte('0' + digitValue(r)))
		default:
			return 0, false
		}
	}
	s := strings.Trim(b.String(), " \t\n\v\f\r")
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg, s = s[0] == '-', s[1:]
	}
	if s == "" || s[0] == '_' || s[len(s)-1] == '_' || strings.Contains(s, "__") {
		return 0, false
	}
	digits := strings.ReplaceAll(s, "_", "")
	if len(digits) > 4300 { // sys.int_info.default_max_str_digits
		return 0, false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, false
		}
	}
	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		return 0, true // "0", "-0", "0_0"
	}
	if neg || len(digits) > 5 {
		return 0, false
	}
	n, _ := strconv.Atoi(digits)
	return n, n <= 65535
}

// pySpace is str.isspace for a non-ASCII rune.
func pySpace(r rune) bool { return unicode.IsSpace(r) }

// digitValue is the decimal value of a Unicode Nd rune: Nd runs are contiguous 0-9 blocks.
func digitValue(r rune) int {
	start := r
	for unicode.IsDigit(start - 1) {
		start--
	}
	return int(r-start) % 10
}
