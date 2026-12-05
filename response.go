package dompdf

import (
	"errors"
	"fmt"
	"strings"

	"go.laravel.com/str"
)

// disposition returns the Content-Disposition laravel-dompdf sends:
// Symfony's HeaderUtils::makeDisposition($kind, $filename, $fallback), with
// the fallback Str::ascii($filename) without %. The name is quoted only when
// it isn't an HTTP token, and a name that isn't ASCII adds filename*.
func disposition(kind, filename string) (string, error) {
	fallback := strings.ReplaceAll(str.ASCII(filename), "%", "")
	for _, b := range []byte(fallback) {
		if b < 0x20 || b > 0x7e {
			return "", errors.New("dompdf: the file name's ASCII fallback must only contain printable ASCII characters")
		}
	}
	if strings.ContainsAny(filename, `/\`) || strings.ContainsAny(fallback, `/\`) {
		return "", fmt.Errorf(`dompdf: the file name %q can't contain the "/" and "\" characters`, filename)
	}

	value := kind + "; filename=" + quote(fallback)
	if fallback != filename {
		value += "; filename*=utf-8''" + rawURLEncode(filename)
	}

	return value, nil
}

// quote is HeaderUtils::quote: a token as it is, anything else as a quoted
// string.
func quote(value string) string {
	token := value != ""
	for _, b := range []byte(value) {
		if !isAlphanumeric(b) && !strings.ContainsRune("!#$%&'*.^_`|~-", rune(b)) {
			token = false

			break
		}
	}
	if token {
		return value
	}

	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + `"`
}

// rawURLEncode is PHP's rawurlencode (RFC 3986).
func rawURLEncode(value string) string {
	var out strings.Builder
	for _, b := range []byte(value) {
		if isAlphanumeric(b) || strings.IndexByte("-._~", b) >= 0 {
			out.WriteByte(b)
		} else {
			fmt.Fprintf(&out, "%%%02X", b)
		}
	}

	return out.String()
}

func isAlphanumeric(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}
