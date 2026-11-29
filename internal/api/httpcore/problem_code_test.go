package httpcore

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
)

// Only a coded refusal carries `code`: another 409, and huma's own refusals, have none, so a client
// that retries a stale save cannot mistake them for one.
func TestOnlyACodedProblemCarriesACode(t *testing.T) {
	InstallProblemErrors()
	if _, ok := huma.NewError(http.StatusUnprocessableEntity, "validation failed").(*ProblemDetail); !ok {
		t.Fatal("huma's own refusal is not a ProblemDetail")
	}
	for name, tc := range map[string]struct {
		problem huma.StatusError
		want    string
	}{
		"stale save":     {CodedConflict(ProblemChannelChanged, "Channel changed", "Refresh it."), "channel_changed"},
		"other conflict": {Conflict("Channel already exists", "Pick another number."), ""},
		"huma's own":     {huma.NewError(http.StatusUnprocessableEntity, "validation failed"), ""},
	} {
		raw, err := json.Marshal(tc.problem)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Status int    `json:"status"`
			Code   string `json:"code"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		if body.Code != tc.want || body.Status != tc.problem.GetStatus() {
			t.Errorf("%s: %s, want code %q", name, raw, tc.want)
		}
		if tc.want == "" && strings.Contains(string(raw), `"code"`) {
			t.Errorf("%s: an uncoded problem serialises a code: %s", name, raw)
		}
	}
}

func TestProblemDetailIsPublishedAsErrorModel(t *testing.T) {
	if got := SchemaName(reflect.TypeFor[*ProblemDetail](), "Error"); got != "ErrorModel" {
		t.Fatalf("schema name = %q", got)
	}
	field, _ := reflect.TypeFor[ProblemDetail]().FieldByName("Code")
	var want []string
	for _, code := range problemCodes {
		want = append(want, string(code))
	}
	got := strings.Split(field.Tag.Get("enum"), ",")
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("code enum = %q, want exactly problemCodes %q", got, want)
	}
}

// A constant left out of problemCodes would also be left out of the enum check above.
func TestProblemCodesListsEveryConstant(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	declared := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			// A spec with no type and no value repeats the previous spec's, as in an iota block.
			coded := false
			for _, s := range gen.Specs {
				spec := s.(*ast.ValueSpec)
				if spec.Type != nil || len(spec.Values) > 0 {
					typ, ok := spec.Type.(*ast.Ident)
					coded = ok && typ.Name == "ProblemCode"
				}
				if coded {
					declared += len(spec.Names)
				}
			}
		}
	}
	if declared != len(problemCodes) {
		t.Fatalf("the package declares %d ProblemCode constants, problemCodes lists %d", declared, len(problemCodes))
	}
}
