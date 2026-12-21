package configapi

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/dlclark/regexp2/v2"
)

// The simple pfappserver and HTML::FormHandler field types. Their behaviour
// is pinned by the cases of testdata/fields (TestFieldTypesGolden).

// acceptAction wraps the check of a field with an accept list: an accepted
// value is valid as is
func acceptAction(accept []string, check func(string) bool, message string) Action {
	return func(v string) (string, string) {
		for _, a := range accept {
			if a == v {
				return v, ""
			}
		}

		if !check(v) {
			return v, message
		}

		return v, ""
	}
}

// IP6AddressActions are the actions of pfappserver::Form::Field::IP6Address
func IP6AddressActions(accept ...string) []Action {
	return []Action{acceptAction(accept, isIPv6, "Value must be an IPv6 address")}
}

// isIPv6 is pf::util::IP::is_ipv6 (Net::IP): an IPv6 address, without a zone
func isIPv6(v string) bool {
	return strings.Contains(v, ":") && net.ParseIP(v) != nil
}

var validIPsRe = regexp.MustCompile(`^((?:\d{1,3}\.){3}\d{1,3},*)+$`)

// IPAddressesActions are the actions of pfappserver::Form::Field::IPAddresses:
// IPv4 addresses separated by commas (valid_ips)
func IPAddressesActions(accept ...string) []Action {
	return []Action{acceptAction(accept, validIPsRe.MatchString, "Value must be an IPv4 address")}
}

var cidrPrefixRe = regexp.MustCompile(`^\d+$`)

// CIDRActions are the actions of pfappserver::Form::Field::CIDR
func CIDRActions(accept ...string) []Action {
	return []Action{acceptAction(accept, validCIDR, "Value must be an IPv4 address in CIDR notation (e.g. 192.168.1.0/24)")}
}

func validCIDR(v string) bool {
	parts := strings.SplitN(v, "/", 3)
	if len(parts) != 2 || !cidrPrefixRe.MatchString(parts[1]) {
		return false
	}

	if prefix, err := strconv.Atoi(parts[1]); err != nil || prefix > 32 {
		return false
	}

	return parts[0] == "0.0.0.0" || validIP(parts[0])
}

// validFQDNRe is $pf::util::VALID_FQDN_REGEX: it has lookarounds
var validFQDNRe = regexp2.MustCompile(`(?=^.{4,253}$)(^((?!-)[a-zA-Z0-9-]{1,63}(?<!-)\.)+[a-zA-Z]{2,63}$)`, regexp2.None)

// validFQDN is pf::util::valid_fqdn
func validFQDN(v string) bool {
	ok, err := validFQDNRe.MatchString(v)
	return err == nil && ok
}

var nonValidPfMACRe = regexp.MustCompile(`^(00|ff)(:00){5}$|^ff(:ff){5}$`)

// validMACOrIP is pf::util::valid_mac_or_ip
func validMACOrIP(v string) bool {
	if validIPRe.MatchString(v) && !nonValidIPRe.MatchString(v) {
		return true
	}

	if nonValidIPRe.MatchString(v) || !validMACRe.MatchString(v) {
		return false
	}

	mac := cleanMAC(v)
	return mac != "" && !nonValidPfMACRe.MatchString(mac) && pfMACRe.MatchString(mac)
}

var pfMACRe = regexp.MustCompile(`^[0-9a-f]{2}(:[0-9a-f]{2}){5}$`)

// SwitchIDActions are the actions of pfappserver::Form::Field::SwitchID: an
// IP address or range, a MAC address (cleaned) or a FQDN. An address of one
// IP (a /32) is that IP.
func SwitchIDActions(accept ...string) []Action {
	const message = "Value must be an IPv4 address or a mac address"
	return []Action{func(v string) (string, string) {
		for _, a := range accept {
			if a == v {
				return v, ""
			}
		}

		_, rangeOK := netAddrIP(v)
		if !rangeOK && !validMACOrIP(v) && !validFQDN(v) {
			return v, message
		}

		if !validIP(v) {
			if validMAC(v) {
				return cleanMAC(v), ""
			}

			if validFQDN(v) {
				return v, ""
			}
		}

		// Perl dies on what NetAddr::IP does not parse
		addr, ok := netAddrIP(v)
		if !ok {
			return v, message
		}

		if addr != "" {
			return addr, ""
		}

		return v, ""
	}}
}

var netAddrKeywords = map[string]string{
	"default": "0.0.0.0/0", "any": "0.0.0.0/0",
	"broadcast": "255.255.255.255/32", "loopback": "127.0.0.1/32", "localhost": "127.0.0.1/32",
}

var ipv4ShortRe = regexp.MustCompile(`^\d+(\.\d+){0,3}$`)

// netAddrIP parses an address as NetAddr::IP->new: an IPv4 address (with
// the short forms of inet_aton), an IPv6 address, with a /prefix or an IPv4
// /netmask, or a keyword. addr is the address when it is a single one
// (num == 1): NetAddr::IP addr, IPv6 uncompressed.
func netAddrIP(v string) (addr string, ok bool) {
	if k, isKeyword := netAddrKeywords[strings.ToLower(v)]; isKeyword {
		v = k
	}

	host, mask, hasMask := strings.Cut(v, "/")
	if ip, isV4 := inetAton(host); isV4 {
		ones := 32
		if hasMask {
			if n, err := strconv.Atoi(mask); err == nil && cidrPrefixRe.MatchString(mask) {
				if n > 32 {
					return "", false
				}

				ones = n
			} else if m, maskV4 := inetAton(mask); maskV4 && strings.Count(mask, ".") == 3 {
				size, bits := net.IPMask(m.To4()).Size()
				if bits == 0 {
					return "", false
				}

				ones = size
			} else {
				return "", false
			}
		}

		if ones == 32 {
			return ip.String(), true
		}

		return "", true
	}

	ip := net.ParseIP(host)
	if ip == nil || !strings.Contains(host, ":") {
		return "", false
	}

	ones := 128
	if hasMask {
		n, err := strconv.Atoi(mask)
		if err != nil || n > 128 || !cidrPrefixRe.MatchString(mask) {
			return "", false
		}

		ones = n
	}

	if ones != 128 {
		return "", true
	}

	groups := make([]string, 8)
	for i := range groups {
		groups[i] = strconv.FormatUint(uint64(binary.BigEndian.Uint16(ip[i*2:])), 16)
	}

	return strings.Join(groups, ":"), true
}

// inetAton parses an IPv4 address as inet_aton: a.b.c.d, a.b.c (c on 16
// bits), a.b (b on 24 bits), a (32 bits)
func inetAton(v string) (net.IP, bool) {
	if !ipv4ShortRe.MatchString(v) {
		return nil, false
	}

	parts := strings.Split(v, ".")
	nums := make([]uint64, len(parts))
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			return nil, false
		}

		nums[i] = n
	}

	last := nums[len(nums)-1]
	maxLast := uint64(1)<<(8*(5-len(nums))) - 1
	if last > maxLast {
		return nil, false
	}

	var n uint64
	for _, p := range nums[:len(nums)-1] {
		if p > 255 {
			return nil, false
		}

		n = n<<8 | p
	}

	n = n<<(8*(5-len(nums))) | last
	ip := make(net.IP, 4)
	binary.BigEndian.PutUint32(ip, uint32(n))
	return ip, true
}

// RegexActions are the actions of pfappserver::Form::Field::Regex: a valid
// Perl regex
func RegexActions() []Action {
	return []Action{func(v string) (string, string) {
		if _, err := regexp2.Compile(v, regexp2.None); err != nil {
			return v, "It must be a valid regex"
		}

		return v, ""
	}}
}

// RE2Actions are the actions of pfappserver::Form::Field::RE2: a valid RE2
// regex
func RE2Actions() []Action {
	return []Action{func(v string) (string, string) {
		if _, err := regexp.Compile(v); err != nil {
			return v, "It must be a valid RE2 regex"
		}

		return v, ""
	}}
}

// JSONActions are the actions of pfappserver::Form::Field::JSON: a JSON
// object or array (decode_json)
func JSONActions() []Action {
	return []Action{func(v string) (string, string) {
		var decoded any
		if err := json.Unmarshal([]byte(v), &decoded); err != nil {
			return v, "malformed JSON string: " + err.Error()
		}

		switch decoded.(type) {
		case map[string]any, []any:
			return v, ""
		}

		return v, "JSON text must be an object or array"
	}}
}

var ipAssignedRe = regexp.MustCompile(`(?i)((?:[0-9A-Fa-f]{2}:){5}[0-9A-Fa-f]{2}:(?:[0-9]{1,3}.){3}(?:[0-9]{1,3}),?)+`)

// IPAssignedActions are the actions of pfappserver::Form::Field::IPAssigned:
// it contains a <mac>:<ip>
func IPAssignedActions() []Action {
	return []Action{func(v string) (string, string) {
		if !ipAssignedRe.MatchString(v) {
			return v, "It must be a valid ip assigned list"
		}

		return v, ""
	}}
}

// PSKLengthActions are the actions of pfappserver::Form::Field::PSKLength: an
// integer of at least 8
func PSKLengthActions() []Action {
	return append(IntegerActions(), func(v string) (string, string) {
		if perlNumber(v) < 8 {
			return v, "Value must be greater or equal to 8"
		}

		return v, ""
	})
}

// PathActions are the actions of pfappserver::Form::Field::Path: an existing
// path, a file or a directory for the file_type "file" or "dir"
func PathActions(fileType string) []Action {
	return []Action{func(v string) (string, string) {
		info, err := os.Stat(v)
		valid := err == nil
		switch {
		case !valid:
		case fileType == "file":
			valid = info.Mode().IsRegular()
		case fileType == "dir":
			valid = info.IsDir()
		}

		if !valid {
			return v, "A valid path is required."
		}

		return v, ""
	}}
}

var strptimeDateRe = regexp.MustCompile(`^\s*(\d{1,4})-(\d{1,2})-(\d{1,2})`)

// DatePickerActions are the actions of pfappserver::Form::Field::DatePicker:
// a date (validate_date, Time::Piece strptime "%Y-%m-%d", what follows the
// date is ignored) from 1970-01-01 to 2038-01-18
func DatePickerActions() []Action {
	return []Action{func(v string) (string, string) {
		if !validDate(v) {
			return v, "Date shouldn't exceed 2038-01-18"
		}

		return v, ""
	}}
}

// validDate is validate_date of pf::util
func validDate(v string) bool {
	m := strptimeDateRe.FindStringSubmatch(v)
	if m == nil {
		return false
	}

	year, _ := strconv.Atoi(m[1])
	month, _ := strconv.Atoi(m[2])
	day, _ := strconv.Atoi(m[3])
	return month >= 1 && month <= 12 && day >= 1 && day <= 31 &&
		year <= 2038 && year >= 1970 && !(year == 2038 && (month > 1 || day > 18))
}

var floatRe = regexp.MustCompile(`^-?([0-9]+)(\.([0-9]+))?$`)

// FloatActions are the actions of HTML::FormHandler::Field::Float: a
// decimal number of at most size digits, precision after the point (0: no
// limit)
func FloatActions(size, precision int) []Action {
	return []Action{
		func(v string) (string, string) { return strings.TrimPrefix(v, "+"), "" },
		func(v string) (string, string) {
			m := floatRe.FindStringSubmatch(v)
			if m == nil {
				return v, "Must be a number. May contain numbers, +, - and decimal separator '.'"
			}

			if total := len(m[1]) + len(m[3]); size > 0 && total > size {
				return v, fmt.Sprintf("Total size of number must be less than or equal to %d, but is %d", size, total)
			}

			if precision > 0 && len(m[3]) > precision {
				return v, fmt.Sprintf("May have a maximum of %s after the decimal point, but has %d", quantDigits(precision), len(m[3]))
			}

			return v, ""
		},
	}
}

// quantDigits is the [quant,_1,digit] of Locale::Maketext
func quantDigits(n int) string {
	if n == 1 {
		return "1 digit"
	}

	return strconv.Itoa(n) + " digits"
}

var (
	emailLocalRe = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+/=?^_`{|}~-]+(\\.[A-Za-z0-9!#$%&'*+/=?^_`{|}~-]+)*$")
	emailLabelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
)

// EmailActions are the actions of HTML::FormHandler::Field::Email: lower
// cased, an address of a fully qualified domain (Email::Valid with fqdn)
func EmailActions() []Action {
	return []Action{
		func(v string) (string, string) { return strings.ToLower(v), "" },
		func(v string) (string, string) {
			if !validEmail(v) {
				return v, "Email should be of the format someuser@example.com"
			}

			return v, ""
		},
	}
}

func validEmail(v string) bool {
	at := strings.LastIndex(v, "@")
	if at <= 0 || !emailLocalRe.MatchString(v[:at]) {
		return false
	}

	labels := strings.Split(v[at+1:], ".")
	if len(labels) < 2 {
		return false
	}

	for _, label := range labels {
		if !emailLabelRe.MatchString(label) {
			return false
		}
	}

	return true
}

var moneyRe = regexp.MustCompile(`^[-+]?\d+(?:\.\d+)?$`)

// MoneyActions are the actions of HTML::FormHandler::Field::Money: a real
// number, without a leading "$", with 2 decimals
func MoneyActions() []Action {
	return []Action{
		func(v string) (string, string) { return strings.TrimPrefix(v, "$"), "" },
		func(v string) (string, string) {
			if !moneyRe.MatchString(v) {
				// the sprintf of the next transform warns on it too
				return v, "Value must be a real number Value cannot be converted to money"
			}

			return roundDecimal(v, 2), ""
		},
	}
}

// roundDecimal is sprintf "%.<places>f" of a decimal string in Perl: the
// number Perl reads (perlAtof), correctly rounded
func roundDecimal(v string, places int) string {
	f, ok := perlAtof(v)
	if !ok {
		return v
	}

	return strconv.FormatFloat(f, 'f', places, 64)
}

// perlAtof is the number Perl 5.26 (Perl_my_atof3) reads from a decimal
// string [-+]<digits>[.<digits>]: the integer part plus the fraction
// divided by its power of 10, in doubles. It is not always the double
// nearest to the string: "1.555" is 1.5550000000000001599 (sprintf "%.2f"
// gives "1.56") while "5.555" is 5.5549999999999997158 ("5.55").
func perlAtof(v string) (float64, bool) {
	s := strings.TrimSpace(v)
	negative := false
	if s != "" && (s[0] == '-' || s[0] == '+') {
		negative = s[0] == '-'
		s = s[1:]
	}

	intDigits, fracDigits, _ := strings.Cut(s, ".")
	if intDigits == "" && fracDigits == "" || len(intDigits)+len(fracDigits) > 18 {
		// beyond what Perl accumulates in an integer: the nearest double
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f, err == nil
	}

	part := func(digits string) (float64, bool) {
		var n uint64
		for _, c := range digits {
			if c < '0' || c > '9' {
				return 0, false
			}
			n = n*10 + uint64(c-'0')
		}

		return float64(n), true
	}

	result, ok := part(intDigits)
	if !ok {
		return 0, false
	}

	if fracDigits != "" {
		frac, ok := part(fracDigits)
		if !ok {
			return 0, false
		}

		// S_mulexp10 with a negative exponent: a division by the power
		power := 1.0
		for range fracDigits {
			power *= 10
		}
		result += frac / power
	}

	if negative {
		result = -result
	}

	return result, true
}

// IntRangeField is a HTML::FormHandler::Field::IntRange: a Select of the
// integers from start to end
func IntRangeField(name string, start, end int) Field {
	return Field{
		Name:           name,
		Type:           "integer",
		Integer:        true,
		RangeStart:     intPtr(start),
		RangeEnd:       intPtr(end),
		NumericOptions: true,
		Options: func() []Option {
			options := make([]Option, 0, end-start+1)
			for i := start; i <= end; i++ {
				s := strconv.Itoa(i)
				options = append(options, Option{Value: s, Label: s})
			}

			return options
		},
	}
}

// CountryOptions are the options of pfappserver::Form::Field::Country
func CountryOptions() []Option {
	return countryOptions
}

var idValidatorRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

// IDValidatorActions are the actions of pfappserver::Base::Form::id_validator:
// the identifier of a <name>
func IDValidatorActions(name string) []Action {
	return []Action{func(v string) (string, string) {
		if !idValidatorRe.MatchString(v) {
			return v, "The " + name + " is invalid. The " + name + " can only contain alphanumeric characters, dashes, period and underscores."
		}

		return v, ""
	}}
}
