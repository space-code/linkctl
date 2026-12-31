package validator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

// The matching follows Apple's documentation of applinks.Details.Components,
// applinks.Defaults and applinks.SubstitutionVariables, and "What's New in Universal
// Links" from WWDC 2019 (query items, "paths" next to "components") and WWDC 2020. The
// results were compared with "swcutil verify" of macOS.

// Outcome tells whether the rules of an AASA file let a link open an app.
type Outcome int

const (
	NotMatched Outcome = iota // no rule covers the link
	Allowed
	Excluded // by a rule with "exclude", or "NOT" in "paths"
	// NoRules means that the entries of the app have neither "components" nor "paths".
	NoRules
)

// LinkMatch is the result of comparing a link with the rules for an app.
type LinkMatch struct {
	Outcome Outcome
	Rule    string   // the rule that decided the outcome, as written in the file
	Rules   []string // all rules for the app
}

type appRules struct {
	appIDs  []string
	defined bool // the entry has "components" or "paths"
	rules   []rule
}

type rule struct {
	source         string
	path, fragment string
	query          string            // pattern for the whole query, unless queryItems is set
	queryItems     map[string]string // name → pattern
	exclude        bool
	caseSensitive  bool
	percentEncoded bool
	variables      map[string][]string
}

// MatchLink checks link against the rules that the AASA file has for appID. As in iOS,
// rules are tried in the order of the file and the first matching one wins.
func (r *Result) MatchLink(appID string, link *url.URL) LinkMatch {
	var rules []rule
	defined := false
	for _, app := range r.rules {
		if slices.Contains(app.appIDs, appID) {
			defined = defined || app.defined
			rules = append(rules, app.rules...)
		}
	}
	if !defined {
		return LinkMatch{Outcome: NoRules}
	}

	match := firstMatch(rules, link)
	for _, rule := range rules {
		match.Rules = append(match.Rules, rule.source)
	}
	return match
}

// AppRuleSet lists the rules that the AASA file has for an app. A rule that has only a
// path is written as that path.
type AppRuleSet struct {
	Opens    []string // links that open the app
	Excluded []string // links that stay in the browser
	Defined  bool     // the entries of the app have "components" or "paths"
	// ExcludesRest means that links which no rule in Opens matches are all excluded, so
	// iOS does not try the file of a less specific domain for them.
	ExcludesRest bool

	rules []rule
}

// Equal reports whether both sets have the same effect, including the order of the rules
// and their options, which Opens and Excluded do not show.
func (s *AppRuleSet) Equal(other *AppRuleSet) bool {
	return s.Defined == other.Defined && slices.EqualFunc(s.rules, other.rules, func(a, b rule) bool {
		return reflect.DeepEqual(a.normalized(), b.normalized())
	})
}

// normalized returns r without what does not affect matching: how it is written and the
// variables that it does not use.
func (r *rule) normalized() rule {
	n := *r
	n.source, n.variables = "", map[string][]string{}
	if len(n.queryItems) == 0 {
		n.queryItems = nil
	}
	patterns := append([]string{r.path, r.query, r.fragment}, slices.Collect(maps.Values(r.queryItems))...)
	for _, pattern := range patterns {
		for _, name := range variable.FindAllString(pattern, -1) {
			name = name[2 : len(name)-1]
			if values, ok := r.variables[name]; ok {
				n.variables[name] = values
			}
		}
	}
	return n
}

// RulesFor returns the rules for appID. Rules after one that matches every link are left
// out, because they have no effect.
func (r *Result) RulesFor(appID string) AppRuleSet {
	var set AppRuleSet
	for _, app := range r.rules {
		if !slices.Contains(app.appIDs, appID) {
			continue
		}
		set.Defined = set.Defined || app.defined
		for _, rule := range app.rules {
			set.rules = append(set.rules, rule)
			if rule.exclude {
				set.Excluded = append(set.Excluded, rule.short())
			} else {
				set.Opens = append(set.Opens, rule.short())
			}
			if everyPath.MatchString(rule.path) && rule.anyQueryAndFragment() {
				set.ExcludesRest = rule.exclude
				return set
			}
		}
	}
	return set
}

// everyPath matches the patterns that match every path, which always starts with a slash.
var everyPath = regexp.MustCompile(`^/?\*+$`)

func (r *rule) anyQueryAndFragment() bool {
	return r.query == "*" && r.fragment == "*" && len(r.queryItems) == 0
}

func (r *rule) short() string {
	if r.anyQueryAndFragment() {
		return r.path
	}
	return r.source
}

func firstMatch(rules []rule, link *url.URL) LinkMatch {
	for _, r := range rules {
		if !r.matches(link) {
			continue
		}
		if r.exclude {
			return LinkMatch{Outcome: Excluded, Rule: r.source}
		}
		return LinkMatch{Outcome: Allowed, Rule: r.source}
	}
	return LinkMatch{Outcome: NotMatched}
}

func (r *rule) matches(link *url.URL) bool {
	return r.matchPath(link.EscapedPath()) &&
		r.matchText(r.fragment, link.EscapedFragment()) &&
		r.matchQuery(encodeQuery(link.RawQuery))
}

// matchPath ignores a trailing slash, as iOS does: "/a" and "/a/" match the same rules.
// It is not documented, see the results of swcutil in the tests.
func (r *rule) matchPath(path string) bool {
	if path == "" {
		path = "/"
	}
	if r.matchText(r.path, path) {
		return true
	}
	if path == "/" {
		return false
	}
	if withoutSlash, ok := strings.CutSuffix(path, "/"); ok {
		return r.matchText(r.path, withoutSlash)
	}
	// The slash is dropped from the rule instead of being added to the path, because "?"
	// does not match a missing slash: "/a" matches "/a/" and "/a/*", but not "/a?".
	directory, ok := strings.CutSuffix(strings.TrimRight(r.path, "*"), "/")
	return ok && r.matchText(directory, path)
}

func (r *rule) matchQuery(rawQuery string) bool {
	if r.queryItems == nil {
		return r.matchText(r.query, rawQuery)
	}

	values := map[string][]string{}
	for item := range strings.SplitSeq(rawQuery, "&") {
		name, value, _ := strings.Cut(item, "=")
		if !r.percentEncoded {
			name = decode(name)
		}
		values[name] = append(values[name], value)
	}
	for name, pattern := range r.queryItems {
		candidates := values[name]
		if len(candidates) == 0 {
			candidates = []string{""} // an absent item is equal to an empty one
		}
		// When a name is repeated, every value has to match.
		for _, value := range candidates {
			if !r.matchText(pattern, value) {
				return false
			}
		}
	}
	return true
}

var variable = regexp.MustCompile(`\$\([^$()]+\)`)

// matchText matches a percent-encoded component of a URL with a pattern: "*" stands for
// any characters, "?" for one character, and "$(name)" for any value of a variable.
func (r *rule) matchText(pattern, encoded string) bool {
	if pattern == "*" {
		return true
	}

	var expr strings.Builder
	expr.WriteString(`(?s`)
	if !r.caseSensitive {
		expr.WriteString(`i`)
	}
	expr.WriteString(`)\A`)
	last := 0
	for _, loc := range variable.FindAllStringIndex(pattern, -1) {
		values, ok := r.variables[pattern[loc[0]+2:loc[1]-1]]
		if !ok {
			continue // an unknown variable stays literal text
		}
		expr.WriteString(wildcards(pattern[last:loc[0]]))
		alternatives := make([]string, len(values))
		for i, v := range values {
			alternatives[i] = wildcards(v)
		}
		if len(values) == 0 {
			return false
		}
		expr.WriteString(`(?:` + strings.Join(alternatives, `|`) + `)`)
		last = loc[1]
	}
	expr.WriteString(wildcards(pattern[last:]))
	expr.WriteString(`\z`)

	// The text is quoted, so this can fail only for a pattern of an absurd size.
	re, err := regexp.Compile(expr.String())
	if err != nil {
		return false
	}
	if !r.percentEncoded {
		encoded = decode(encoded)
	}
	return re.MatchString(encoded)
}

func wildcards(text string) string {
	return strings.NewReplacer(`\*`, `.*`, `\?`, `.`).Replace(regexp.QuoteMeta(text))
}

// encodeQuery percent-encodes the characters that Foundation's URL encodes in a query.
// url.URL encodes the path and the fragment, but keeps the query as it was typed.
// Existing escapes are kept.
func encodeQuery(query string) string {
	var out strings.Builder
	for _, b := range []byte(query) {
		if b <= ' ' || b >= 0x7f || strings.IndexByte("\"<>[\\]^`{|}", b) >= 0 {
			fmt.Fprintf(&out, "%%%02X", b)
		} else {
			out.WriteByte(b)
		}
	}
	return out.String()
}

func decode(s string) string {
	if decoded, err := url.PathUnescape(s); err == nil {
		return decoded
	}
	return s
}

// parseRules reads the rules of an entry in "details". Malformed rules are reported to
// res and left out.
func parseRules(applinks, entry map[string]any, index int, res *Result) appRules {
	app := appRules{appIDs: entryAppIDs(entry)}
	variables := parseVariables(applinks["substitutionVariables"])

	// The more specific defaults win.
	defaults := map[string]any{}
	for _, level := range []map[string]any{applinks, entry} {
		if d, ok := level["defaults"].(map[string]any); ok {
			maps.Copy(defaults, d)
		}
	}

	add := func(kind string, position int, source string, values map[string]any) {
		merged := maps.Clone(defaults)
		maps.Copy(merged, values)
		r, err := parseRule(merged)
		if err != nil {
			res.Issues = append(res.Issues, Issue{
				Level:   "warning",
				Message: fmt.Sprintf("Rule #%d in '%s' of AASA details entry #%d is not valid: %v", position, kind, index, err),
			})
			return
		}
		r.source, r.variables = source, variables
		app.rules = append(app.rules, r)
	}
	notAnObject := map[string]any{"/": nil}

	// iOS 13 and later ignore "paths" when there are "components".
	if raw, ok := entry["components"]; ok {
		app.defined = true
		components, _ := raw.([]any)
		for i, c := range components {
			values, ok := c.(map[string]any)
			if !ok {
				values = notAnObject
			}
			add("components", i, componentSource(values), values)
		}
	} else if raw, ok := entry["paths"]; ok {
		app.defined = true
		paths, _ := raw.([]any)
		for i, p := range paths {
			path, ok := p.(string)
			if !ok {
				add("paths", i, "", notAnObject)
				continue
			}
			pattern, exclude := strings.CutPrefix(path, "NOT ")
			add("paths", i, path, map[string]any{"/": strings.TrimSpace(pattern), "exclude": exclude})
		}
	}
	return app
}

func parseRule(values map[string]any) (rule, error) {
	r := rule{path: "*", query: "*", fragment: "*", caseSensitive: true, percentEncoded: true}

	for key, dst := range map[string]*string{"/": &r.path, "#": &r.fragment} {
		if raw, ok := values[key]; ok {
			if *dst, ok = raw.(string); !ok {
				return rule{}, fmt.Errorf("'%s' must be a string", key)
			}
		}
	}
	for key, dst := range map[string]*bool{
		"exclude": &r.exclude, "caseSensitive": &r.caseSensitive, "percentEncoded": &r.percentEncoded,
	} {
		if raw, ok := values[key]; ok {
			if *dst, ok = raw.(bool); !ok {
				return rule{}, fmt.Errorf("'%s' must be true or false", key)
			}
		}
	}

	switch query := values["?"].(type) {
	case nil:
		if _, ok := values["?"]; ok {
			return rule{}, fmt.Errorf("'?' must be a string or an object")
		}
	case string:
		r.query = query
	case map[string]any:
		r.queryItems = make(map[string]string, len(query))
		for name, raw := range query {
			pattern, ok := raw.(string)
			if !ok {
				return rule{}, fmt.Errorf("'%s' in '?' must be a string", name)
			}
			r.queryItems[name] = pattern
		}
	default:
		return rule{}, fmt.Errorf("'?' must be a string or an object")
	}
	return r, nil
}

// componentSource renders a component on one line without its comment.
func componentSource(component map[string]any) string {
	c := maps.Clone(component)
	delete(c, "comment")
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(c); err != nil {
		return ""
	}
	return strings.TrimSpace(out.String())
}

const (
	lower  = "abcdefghijklmnopqrstuvwxyz"
	upper  = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	digits = "0123456789"
)

func parseVariables(raw any) map[string][]string {
	chars := func(s string) []string { return strings.Split(s, "") }
	variables := map[string][]string{
		"alpha":  chars(lower + upper),
		"upper":  chars(upper),
		"lower":  chars(lower),
		"alnum":  chars(lower + upper + digits),
		"digit":  chars(digits),
		"xdigit": chars(digits + "abcdefABCDEF"),
		"region": isoRegions,
		"lang":   isoLanguages,
	}
	custom, _ := raw.(map[string]any)
	for name, list := range custom {
		items, _ := list.([]any)
		values := make([]string, 0, len(items))
		for _, item := range items {
			if s, ok := item.(string); ok {
				values = append(values, s)
			}
		}
		variables[name] = values
	}
	return variables
}
