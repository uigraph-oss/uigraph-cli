package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const embedSpec = `openapi: 3.0.3
paths:
  /refunds:
    parameters: []
    post: { operationId: createRefund }
  /refunds/{id}:
    get: { summary: Look up }
  /health:
    get: { operationId: health }
`

func embedChecker(t *testing.T, apis ...APIRef) *EmbedChecker {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"public.yaml": embedSpec,
		"admin.yaml":  "paths:\n  /health:\n    get: { operationId: health }\n",
		"api.proto":   "service Refunds {\n  rpc CreateRefund (Req) returns (Res);\n}\n",
		"api.graphql": "type Query {\n  refund(id: ID!): Refund\n}\ntype Refund { id: ID! }\n",
		"empty.yaml":  "openapi: 3.0.3\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i := range apis {
		apis[i].Path = filepath.Join(dir, apis[i].Path)
	}
	return NewEmbedChecker(&Config{
		Service:              Service{Name: "Payments"},
		APIs:                 apis,
		ArchitectureDiagrams: []ArchDiagramRef{{Name: "Refund Flow"}, {Name: "Read / Write Path"}, {Name: "結帳"}},
		Docs: []DocRef{
			{Name: "How refunds work", FileType: WalkthroughFileType, Video: &VideoFile{Source: []byte("title: Refunding\n")}},
			{Name: "Demo", FileType: "video"},
			{Name: "Runbook", FileType: "markdown"},
		},
	})
}

func TestEmbedNames(t *testing.T) {
	public := APIRef{Name: "Public", Type: "openapi", Path: "public.yaml"}
	admin := APIRef{Name: "Admin", Type: "openapi", Path: "admin.yaml"}
	grpc := APIRef{Name: "RPC", Type: "grpc", Path: "api.proto"}
	graphql := APIRef{Name: "Graph", Type: "graphql", Path: "api.graphql"}
	empty := APIRef{Name: "Empty", Type: "openapi", Path: "empty.yaml"}

	for _, tc := range []struct {
		doc  string
		apis []APIRef
		want string // part of the only warning, or nothing
	}{
		{doc: "[[diagram: Refund Flow]] [[Diagram:refund-flow]] [[diagram: 結帳]]"},
		{doc: "[[diagram: Read / Write Path]]"},
		{doc: "[[diagram: Refund Flwo]]", want: `[[diagram: Refund Flwo]]: this config has no diagram named "Refund Flwo"`},
		{doc: "[[diagram: Nope]] and [[diagram: Nope]]", want: "no diagram"},
		// Another service's: not known here, so nothing is claimed.
		{doc: "[[diagram: Orders / Checkout Flow]]"},
		{doc: "[[diagram: payments / Refund Flow]]"},
		{doc: "[[diagram: Payments / Nope]]", want: `no diagram named "Nope"`},
		{doc: "[[video: How refunds work]] [[video: refunding]] [[video: Demo]]"},
		{doc: "[[video: Runbook]]", want: `no video named "Runbook"`},
		{doc: "[[api: createRefund]] [[api: POST /refunds]] [[api: Public / createRefund]] [[api: GET /refunds/{id}]]", apis: []APIRef{public}},
		{doc: "[[api: GET /nope]]", apis: []APIRef{public}, want: `no API operation named "GET /nope"`},
		{doc: "[[api: health]]", apis: []APIRef{public, admin}, want: "2 API operations"},
		{doc: "[[api: Admin / health]]", apis: []APIRef{public, admin}},
		{doc: "[[api: Admin / helth]]", apis: []APIRef{public, admin}, want: "Admin / helth"},
		{doc: "[[api: Orders / createOrder]]", apis: []APIRef{public, admin}},
		{doc: "[[api: CreateRefund]]", apis: []APIRef{grpc}},
		{doc: "[[api: DeleteRefund]]", apis: []APIRef{grpc}, want: "no API operation"},
		{doc: "[[api: refund]]", apis: []APIRef{graphql}},
		{doc: "[[api: order]]", apis: []APIRef{graphql}, want: "no API operation"},
		{doc: "[[api: anything]]", want: "no API operation"},
		// Nothing could be read from this spec, so nothing is claimed.
		{doc: "[[api: anything]]", apis: []APIRef{public, empty}},
		// Shown as typed, or not an embed.
		{doc: "`[[diagram: Nope]]` ``[[diagram: Nope]]``"},
		{doc: "```md\n[[diagram: Nope]]\n```\n[[diagram: Refund Flow]]"},
		{doc: "- ~~~\n  [[diagram: Nope]]\n  ~~~\n"},
		{doc: "```md\n[[diagram: Refund Flow]]\n```\n[[diagram: Nope]]", want: "Nope"},
		{doc: "<!-- [[diagram: Nope]] -->"},
		{doc: "[[Nope]] [[table: users]] [[diagram: ]]"},
	} {
		got := embedChecker(t, append([]APIRef{}, tc.apis...)...).Check(DocRef{Path: "a.md"}, []byte(tc.doc))
		if tc.want == "" && len(got) != 0 || tc.want != "" && (len(got) != 1 || !strings.Contains(got[0], tc.want)) {
			t.Errorf("%q: got %q, want %q", tc.doc, got, tc.want)
		}
	}
}

func TestEmbedsAreOnlyInMarkdown(t *testing.T) {
	c := embedChecker(t)
	text := []byte("[[diagram: Nope]]")
	if got := c.Check(DocRef{Path: "a.html", FileType: "html"}, text); got != nil {
		t.Errorf("html: %q", got)
	}
	if got := c.Check(DocRef{Path: "RUNBOOK", FileType: "markdown"}, text); len(got) != 1 {
		t.Errorf("markdown without an extension: %q", got)
	}
}
