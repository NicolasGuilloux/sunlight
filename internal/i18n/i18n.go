// Package i18n renders the texts the server writes for people (download
// hints, attention notes, prompts) in the language each client asks for.
//
// A Text keeps a message key and its arguments rather than a rendered
// string, so the same download or prompt is sent in French to one client
// and in English to another. Machine-readable fields never depend on it.
package i18n

import (
	"fmt"
	"strconv"
	"strings"
)

// Languages with a translation of every message. English is the fallback.
const (
	English = "en"
	French  = "fr"
)

// Supported returns the supported language of a tag ("fr-FR", "fr_CA",
// "FR" -> "fr"), or false.
func Supported(tag string) (string, bool) {
	tag = strings.ToLower(strings.TrimSpace(tag))
	base, _, _ := strings.Cut(strings.ReplaceAll(tag, "_", "-"), "-")
	switch base {
	case English, French:
		return base, true
	}
	return "", false
}

// Pick returns the supported language of tag, else English.
func Pick(tag string) string {
	if l, ok := Supported(tag); ok {
		return l
	}
	return English
}

// Negotiate picks the language of a request: the query (lang=), then the
// first supported language of Accept-Language (in its order, q=0 left out),
// then def (the server's --language), then English.
func Negotiate(query, acceptLanguage, def string) string {
	if l, ok := Supported(query); ok {
		return l
	}
	for _, part := range strings.Split(acceptLanguage, ",") {
		tag, params, _ := strings.Cut(part, ";")
		if q, ok := strings.CutPrefix(strings.TrimSpace(params), "q="); ok {
			if v, err := strconv.ParseFloat(strings.TrimSpace(q), 64); err == nil && v <= 0 {
				continue
			}
		}
		if l, ok := Supported(tag); ok {
			return l
		}
	}
	return Pick(def)
}

// Text is a message to render later in a given language. Args are strings,
// numbers, Bytes or other Texts (rendered in the same language).
type Text struct {
	Key  string
	Args []any
}

// New returns the message key with its arguments.
func New(key string, args ...any) Text { return Text{Key: key, Args: args} }

// Raw is a text shown as it is in every language (a name, a message from a
// definition the user wrote).
func Raw(s string) Text {
	if s == "" {
		return Text{}
	}
	return Text{Args: []any{s}}
}

// IsZero reports an empty text.
func (t Text) IsZero() bool { return t.Key == "" && len(t.Args) == 0 }

// Ptr returns a pointer to t, nil for an empty text.
func (t Text) Ptr() *Text {
	if t.IsZero() {
		return nil
	}
	return &t
}

// String renders t in lang (any tag; unsupported ones give English).
func (t Text) String(lang string) string {
	if t.Key == "" {
		if len(t.Args) == 0 {
			return ""
		}
		return fmt.Sprint(t.Args[0])
	}
	l := Pick(lang)
	format, ok := catalog[t.Key][l]
	if !ok {
		if format, ok = catalog[t.Key][English]; !ok {
			format = t.Key
		}
	}
	args := make([]any, len(t.Args))
	for i, a := range t.Args {
		switch v := a.(type) {
		case Text:
			args[i] = v.String(l)
		case *Text:
			if v != nil {
				args[i] = v.String(l)
			} else {
				args[i] = ""
			}
		case Bytes:
			args[i] = FormatBytes(int64(v), l)
		default:
			args[i] = a
		}
	}
	return fmt.Sprintf(format, args...)
}

// Bytes is a size argument, written with the units of the language (Go,
// Mo in French) and its decimal separator.
type Bytes int64

// FormatBytes writes n in decimal units (1 GB = 10^9 bytes, as Apple
// platforms, Steam and disk makers show sizes) with one decimal under 10 of
// a unit ("2.3 GB", "2,3 Go", "820 MB").
func FormatBytes(n int64, lang string) string {
	fr := Pick(lang) == French
	units := []string{"B", "KB", "MB", "GB", "TB"}
	if fr {
		units = []string{"o", "Ko", "Mo", "Go", "To"}
	}
	f := float64(n)
	i := 0
	for f >= 1000 && i < len(units)-1 {
		f /= 1000
		i++
	}
	var s string
	if f < 10 && i > 0 {
		s = strconv.FormatFloat(f, 'f', 1, 64)
		s = strings.TrimSuffix(s, ".0")
	} else {
		s = strconv.FormatFloat(f, 'f', 0, 64)
	}
	if fr {
		s = strings.ReplaceAll(s, ".", ",")
	}
	return s + " " + units[i]
}
