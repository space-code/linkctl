package validator_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/space-code/linkctl/internal/validator"
)

const testAppID = "ABCDE12345.com.example.app"

// validate serves an AASA file with the given "applinks" and returns its report.
func validate(t *testing.T, applinks string) *validator.Result {
	t.Helper()
	server := newAASAServer(t, `{"applinks": `+applinks+`}`)
	res, err := validator.ValidateDeepLink(server.URL, server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// entry returns "applinks" with one app and the given JSON next to its ID.
func entry(rules string) string {
	return `{"details": [{"appIDs": ["` + testAppID + `"], ` + rules + `}]}`
}

func TestMatchLink(t *testing.T) {
	// The example from Apple's "Supporting associated domains".
	apple := entry(`"components": [
		{"#": "no_universal_links", "exclude": true},
		{"/": "/buy/*"},
		{"/": "/help/website/*", "exclude": true},
		{"/": "/help/*", "?": {"articleNumber": "????"}}]`)
	// The example from Apple's applinks.SubstitutionVariables.
	food := `{"substitutionVariables": {"food": ["burrito", "p?zza*"], "none": []}, "details": [{"appID": "` + testAppID + `",
		"components": [{"/": "/$(lang)_$(region)/$(food)/"}, {"/": "/id/$(digit)$(xdigit)"}, {"/": "/$(unknown)"}, {"/": "/none$(none)"}]}]}`

	tests := []struct {
		name, applinks, link string
		want                 validator.Outcome
	}{
		{"path", apple, "/buy/1/2", validator.Allowed},
		{"unlisted path", apple, "/profile", validator.NotMatched},
		{"paths are case-sensitive", apple, "/BUY/1", validator.NotMatched},
		{"excluded path", apple, "/help/website/a", validator.Excluded},
		{"an earlier rule wins", apple, "/buy/1#no_universal_links", validator.Excluded},
		{"query item", apple, "/help/a?x=1&articleNumber=1234", validator.Allowed},
		{"wrong query item", apple, "/help/a?articleNumber=123", validator.NotMatched},
		{"missing query item", apple, "/help/a", validator.NotMatched},
		{"every repeated item has to match", apple, "/help/a?articleNumber=1234&articleNumber=1", validator.NotMatched},

		{"whole query", entry(`"components": [{"/": "/abc", "?": "def"}]`), "/abc?def", validator.Allowed},
		{"whole query is missing", entry(`"components": [{"/": "/abc", "?": "def"}]`), "/abc", validator.NotMatched},
		{"absent item is empty", entry(`"components": [{"?": {"a": "*"}}]`), "/", validator.Allowed},
		{"at least one character", entry(`"components": [{"?": {"a": "?*"}}]`), "/?a=", validator.NotMatched},
		{"empty component", entry(`"components": [{}]`), "/any?a#b", validator.Allowed},
		{"no path in the link", entry(`"components": [{"/": "/"}]`), "", validator.Allowed},
		{"special characters are literal", entry(`"components": [{"/": "/a.b+(c)"}]`), "/aXb+(c)", validator.NotMatched},
		{"wildcards inside a path", entry(`"components": [{"/": "/*/order/?"}]`), "/a/b/order/1", validator.Allowed},

		{"order matters", entry(`"components": [{"/": "/a/*"}, {"/": "/a/b", "exclude": true}]`), "/a/b", validator.Allowed},
		{"no components", entry(`"components": []`), "/a", validator.NotMatched},
		{"no rules", entry(`"comment": ""`), "/a", validator.NoRules},

		{"paths", entry(`"paths": ["NOT /a/b", "/a/*"]`), "/a/c?x#y", validator.Allowed},
		{"NOT in paths", entry(`"paths": ["NOT /a/b", "/a/*"]`), "/a/b", validator.Excluded},
		{"any path", entry(`"paths": ["*"]`), "/a", validator.Allowed},
		{"components replace paths", entry(`"paths": ["*"], "components": [{"/": "/a"}]`), "/b", validator.NotMatched},

		{"directory itself", entry(`"components": [{"/": "/a/*"}]`), "/a", validator.Allowed},
		{"excluded directory itself", entry(`"components": [{"/": "/a/*", "exclude": true}, {"/": "*"}]`), "/a", validator.Excluded},
		{"longer name than the directory", entry(`"components": [{"/": "/a/*"}]`), "/ab", validator.NotMatched},
		{"directory with a slash", entry(`"components": [{"/": "/a/*"}]`), "/a/", validator.Allowed},

		{"case-insensitive", entry(`"components": [{"/": "/Buy", "caseSensitive": false}]`), "/bUY", validator.Allowed},
		{"encoded by default", entry(`"components": [{"/": "/caf%C3%A9"}]`), "/caf%C3%A9", validator.Allowed},
		{"unicode needs percentEncoded", entry(`"components": [{"/": "/café"}]`), "/caf%C3%A9", validator.NotMatched},
		{"unicode", entry(`"components": [{"/": "/caf?", "?": {"é": "ü"}, "percentEncoded": false}]`), "/caf%C3%A9?%C3%A9=%C3%BC", validator.Allowed},

		{"typed unicode in the query", entry(`"components": [{"?": {"n": "%C3%A9%20x"}}]`), "/?n=é x", validator.Allowed},
		{"typed unicode is encoded", entry(`"components": [{"?": {"n": "?"}}]`), "/?n=é", validator.NotMatched},
		{"typed unicode without percentEncoded", entry(`"components": [{"?": {"n": "?"}, "percentEncoded": false}]`), "/?n=é", validator.Allowed},
		{"escapes in the query are kept", entry(`"components": [{"?": "n=%C3%A9%C3%A9"}]`), "/?n=%C3%A9é", validator.Allowed},

		{"entry defaults", entry(`"defaults": {"caseSensitive": false}, "components": [{"/": "/A"}]`), "/a", validator.Allowed},
		{"component overrides defaults", entry(`"defaults": {"caseSensitive": false}, "components": [{"/": "/A", "caseSensitive": true}]`), "/a", validator.NotMatched},
		{
			"entry overrides domain defaults",
			`{"defaults": {"caseSensitive": false}, "details": [{"appID": "` + testAppID + `", "defaults": {"caseSensitive": true}, "components": [{"/": "/A"}]}]}`,
			"/a", validator.NotMatched,
		},

		{"variables", food, "/en_US/burrito/", validator.Allowed},
		{"wildcards in a variable", food, "/fr_CA/pizza-xl/", validator.Allowed},
		{"unknown region", food, "/en_XX/burrito/", validator.NotMatched},
		{"characters", food, "/id/7F", validator.Allowed},
		{"wrong characters", food, "/id/F7", validator.NotMatched},
		{"unknown variable is literal", food, "/unknown", validator.NotMatched},
		{"variable without values", food, "/none", validator.NotMatched},

		{
			"entries of the same app are read in order",
			`{"details": [{"appID": "` + testAppID + `", "paths": ["NOT /a"]}, {"appID": "X.y", "paths": ["/b"]}, {"appIDs": ["` + testAppID + `"], "paths": ["*"]}]}`,
			"/a", validator.Excluded,
		},
		{
			"rules of other apps are ignored",
			`{"details": [{"appID": "X.y", "paths": ["*"]}, {"appID": "` + testAppID + `", "paths": ["/b"]}]}`,
			"/a", validator.NotMatched,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			link, err := url.Parse("https://example.com" + tt.link)
			if err != nil {
				t.Fatal(err)
			}
			if got := validate(t, tt.applinks).MatchLink(testAppID, link); got.Outcome != tt.want {
				t.Errorf("got %+v, want outcome %d", got, tt.want)
			}
		})
	}
}

// The expected values are the answers of "swcutil verify" from macOS 26 for the same files.
func TestMatchLink_SameAsSwcutil(t *testing.T) {
	const variables = `"components": [{"/": "/$(lang)_$(region)/$(food)/"}]`

	tests := []struct {
		link, rules string
		opens       bool
	}{
		{"/a/b", `"components": [{"/": "/a/*"}]`, true},
		{"/c", `"components": [{"/": "/a/*"}]`, false},
		{"/a", `"components": [{"/": "/a/*"}]`, true},
		{"/a", `"components": [{"/": "/a/*", "exclude": true}, {"/": "*"}]`, false},
		{"/a/", `"components": [{"/": "/a/*"}]`, true},
		{"", `"components": [{"/": "/"}]`, true},
		{"/A/b", `"components": [{"/": "/a/*"}]`, false},
		{"/A/b", `"components": [{"/": "/a/*", "caseSensitive": false}]`, true},
		{"/a/x", `"components": [{"/": "/a/x", "exclude": true}, {"/": "/a/*"}]`, false},
		{"/a/b/order/1", `"components": [{"/": "/*/order/?"}]`, true},
		{"/h?n=1234&n=1", `"components": [{"/": "/h", "?": {"n": "????"}}]`, false},
		{"/h", `"components": [{"/": "/h", "?": {"n": "*"}}]`, true},
		{"/h?n=", `"components": [{"/": "/h", "?": {"n": "?*"}}]`, false},
		{"/caf%C3%A9", `"components": [{"/": "/caf?", "percentEncoded": false}]`, true},
		{"/b", `"paths": ["*"], "components": [{"/": "/a"}]`, false},
		{"/a", `"paths": ["NOT /a", "*"]`, false},
		{"/en_US/pizza/", variables, true},
		{"/en_XX/pizza/", variables, false},
		{"/en_UK/pizza/", variables, false},

		{"/ab", `"components": [{"/": "/a/*"}]`, false},
		{"/a", `"components": [{"/": "/a/"}]`, true},
		{"/a/", `"components": [{"/": "/a"}]`, true},
		{"/a", `"components": [{"/": "/a/?*"}]`, false},
		{"/a", `"components": [{"/": "/a/**"}]`, true},
		{"/a", `"components": [{"/": "/a/*/"}]`, false},
		{"/x/a", `"components": [{"/": "/*/a/*"}]`, true},
		{"/x", `"components": [{"/": "/*/a/*"}]`, false},
		{"/a", `"paths": ["/a/*"]`, true},
		{"/a", `"paths": ["/a/"]`, true},
		{"/a", `"paths": ["NOT /a/*", "*"]`, false},
		{"/a?x=1", `"components": [{"/": "/a/*"}]`, true},
		{"/abc", `"components": [{"/": "/abc?"}]`, false},
		{"/abc", `"components": [{"/": "/????"}]`, false},
		{"/abcd/", `"components": [{"/": "/?????*"}]`, true},

		// Names of query items are case-sensitive even with "caseSensitive": false.
		{"/h?articlenumber=1234", `"components": [{"/": "/h", "?": {"articleNumber": "????"}, "caseSensitive": false}]`, false},
		{"/h?articleNumber=ABCD", `"components": [{"/": "/h", "?": {"articleNumber": "abcd"}, "caseSensitive": false}]`, true},
		{"/h?a=1", `"components": [{"/": "/h", "?": {"A": "?*"}}]`, false},
		{"/h?n=%C3%A9", `"components": [{"/": "/h", "?": {"n": "%C3%A9"}}]`, true},
		{"/h?n=%C3%A9", `"components": [{"/": "/h", "?": {"n": "?"}}]`, false},
	}
	for _, tt := range tests {
		t.Run(tt.link+" "+tt.rules, func(t *testing.T) {
			t.Parallel()
			link, err := url.Parse("https://example.com" + tt.link)
			if err != nil {
				t.Fatal(err)
			}
			applinks := strings.Replace(entry(tt.rules), "{", `{"substitutionVariables": {"food": ["p?zza"]}, `, 1)
			if got := validate(t, applinks).MatchLink(testAppID, link); (got.Outcome == validator.Allowed) != tt.opens {
				t.Errorf("got %+v, swcutil says %v", got, tt.opens)
			}
		})
	}
}

func TestMatchLink_ReportsRules(t *testing.T) {
	res := validate(t, entry(`"components": [{"/": "/a&b", "comment": "text"}, {"/": "/c", "exclude": true}]`))
	link := &url.URL{Scheme: "https", Host: "example.com", Path: "/c"}

	got := res.MatchLink(testAppID, link)
	if got.Rule != `{"/":"/c","exclude":true}` || strings.Join(got.Rules, " ") != `{"/":"/a&b"} {"/":"/c","exclude":true}` {
		t.Errorf("unexpected rules: %+v", got)
	}
}

func TestValidateDeepLink_MalformedRules(t *testing.T) {
	for _, rules := range []string{
		`"components": ["/a"]`,
		`"components": [{"/": 1}]`,
		`"components": [{"?": null}]`,
		`"components": [{"?": ["a"]}]`,
		`"components": [{"?": {"a": 1}}]`,
		`"components": [{"/": "/a", "exclude": "true"}]`,
		`"paths": [1]`,
	} {
		res := validate(t, entry(rules))
		if len(res.Issues) != 1 || res.Issues[0].Level != "warning" || !strings.Contains(res.Issues[0].Message, "Rule #0") {
			t.Errorf("%s: unexpected issues: %+v", rules, res.Issues)
		}
		if got := res.MatchLink(testAppID, &url.URL{Path: "/a"}); got.Outcome != validator.NotMatched {
			t.Errorf("%s: a malformed rule was used: %+v", rules, got)
		}
	}
}

func TestRulesFor(t *testing.T) {
	res := validate(t, `{"details": [
		{"appID": "`+testAppID+`", "components": [{"/": "/a", "comment": "x"}, {"/": "/b", "exclude": true}, {"/": "/c", "?": {"n": "1"}}, {}, {"/": "/unused"}]},
		{"appID": "X.y", "paths": ["/other"]}]}`)
	got := res.RulesFor(testAppID)
	if !got.Defined || strings.Join(got.Opens, " ") != `/a {"/":"/c","?":{"n":"1"}} *` || strings.Join(got.Excluded, " ") != "/b" {
		t.Errorf("unexpected rules: %+v", got)
	}
	if got := res.RulesFor("X.unknown"); got.Defined || got.Opens != nil {
		t.Errorf("rules for an app that is not listed: %+v", got)
	}
}

func TestAppRuleSet_Equal(t *testing.T) {
	rules := func(applinks string) *validator.AppRuleSet {
		set := validate(t, applinks).RulesFor(testAppID)
		return &set
	}
	entry := func(rest string) string { return `{"details": [{"appID": "` + testAppID + `", ` + rest + `}]}` }
	base := rules(entry(`"components": [{"/": "/a", "comment": "x"}, {"/": "/$(v)", "exclude": true}]`))
	for name, tt := range map[string]struct {
		other string
		want  bool
	}{
		"comment":  {entry(`"components": [{"/": "/a"}, {"exclude": true, "/": "/$(v)"}]`), true},
		"paths":    {entry(`"paths": ["/a", "NOT /$(v)"]`), true},
		"order":    {entry(`"components": [{"/": "/$(v)", "exclude": true}, {"/": "/a"}]`), false},
		"default":  {entry(`"defaults": {"caseSensitive": false}, "components": [{"/": "/a"}, {"/": "/$(v)", "exclude": true}]`), false},
		"variable": {`{"substitutionVariables": {"v": ["b"]}, ` + entry(`"paths": ["/a", "NOT /$(v)"]`)[1:], false},
		"unused":   {`{"substitutionVariables": {"w": ["b"]}, ` + entry(`"paths": ["/a", "NOT /$(v)"]`)[1:], true},
	} {
		if got := base.Equal(rules(tt.other)); got != tt.want {
			t.Errorf("%s: equal = %v, want %v", name, got, tt.want)
		}
	}
}
