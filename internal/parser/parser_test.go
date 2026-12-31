package parser

import (
	"testing"

	"github.com/space-code/linkctl/internal/models"
)

func TestParse(t *testing.T) {
	tests := []struct {
		in, raw, host, path string
		linkType            models.LinkType
	}{
		{"https://Example.com/A", "https://example.com/A", "example.com", "/A", models.LinkTypeUniversalLink},
		{"example.com/a", "https://example.com/a", "example.com", "/a", models.LinkTypeUniversalLink},
		{"example.com:8080/a", "https://example.com:8080/a", "example.com:8080", "/a", models.LinkTypeUniversalLink},
		{"example.com/?u=https://x.com", "https://example.com/?u=https://x.com", "example.com", "/", models.LinkTypeUniversalLink},
		{"myapp://profile/1", "myapp://profile/1", "profile", "/1", models.LinkTypeCustomScheme},
		{"myapp:///profile", "myapp:///profile", "", "/profile", models.LinkTypeCustomScheme},
		{"localhost:3000/a", "https://localhost:3000/a", "localhost:3000", "/a", models.LinkTypeUniversalLink},
		{"tel:5551234", "tel:5551234", "", "5551234", models.LinkTypeCustomScheme},
		{"myapp:42", "myapp:42", "", "42", models.LinkTypeCustomScheme},
		{"com.example.myapp:5551234", "com.example.myapp:5551234", "", "5551234", models.LinkTypeCustomScheme},
		{"myapp://", "myapp:", "", "", models.LinkTypeCustomScheme},
		{"myapp:profile", "myapp:profile", "", "profile", models.LinkTypeCustomScheme},
		{"com.example.myapp:/callback", "com.example.myapp:/callback", "", "/callback", models.LinkTypeCustomScheme},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			link, err := Parse(tt.in)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if link.Raw != tt.raw || link.Host != tt.host || link.Path != tt.path || link.Type != tt.linkType {
				t.Errorf("got %+v", link)
			}
		})
	}
}

func TestParse_Invalid(t *testing.T) {
	for _, in := range []string{"", "  ", "https:///path", "https://", "https:example.com", "https://:8080/x", "://x", "::not-a-url"} {
		if link, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) = %+v, want an error", in, link)
		}
	}
}
