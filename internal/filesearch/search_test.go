package filesearch

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSearchLineNumbersAndSnippetBounds(t *testing.T) {
	p, err := New(Options{ContentQuery: "port", AllLines: true})
	if err != nil {
		t.Fatal(err)
	}
	// The UTF-8 width of Kelvin sign changes under case folding.
	text := "Key\r\nK Port port\r\n\n" + strings.Repeat("界", 270) + "PORT" + strings.Repeat("界", 90) + "\npassword=hidden port"
	var hits []Match
	p.matchText(text, Match{}, func(m Match) bool { hits = append(hits, m); return true })
	if len(hits) != 3 || hits[0].Line != 2 || hits[1].Line != 4 || hits[2].Line != 5 {
		t.Fatalf("incorrect line numbers: %+v", hits)
	}
	if !utf8.ValidString(hits[1].Snippet) || len(hits[1].Snippet) > maxSnippet || !strings.Contains(hits[1].Snippet, "PORT") || strings.Contains(hits[2].Snippet, "hidden") {
		t.Fatalf("incorrect snippet: %+v", hits)
	}
	n := 0
	p.matchText(text, Match{}, func(Match) bool { n++; return false })
	if n != 1 {
		t.Fatalf("continued after result limit: %d", n)
	}
}

func TestSearchRejectsInvalidInputBeforeIO(t *testing.T) {
	if _, err := New(Options{NamePattern: "["}); err == nil {
		t.Fatal("invalid pattern accepted")
	}
	p, err := New(Options{NamePattern: "*.LOG", MaxResults: 999, MaxDepth: 100})
	if err != nil || !p.matches("app.log") || p.matches("app.conf") || p.limit != 500 || p.depth != 8 {
		t.Fatalf("invalid plan: %+v %v", p, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.Run(ctx, nil, "/", View{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel before I/O: %v", err)
	}
}
