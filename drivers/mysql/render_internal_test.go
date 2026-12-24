package mysql

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// TestRenderFuncAvg_versionCast builds a minimal avg(actor_id) *ast.FuncNode
// by parsing SLQ and extracting the node, rather than constructing one
// directly: ast.FuncNode (libsq/ast/func.go) has no exported constructor —
// its fnName field is unexported and Text() reads from an ANTLR parse-tree
// context that only the parser populates. Parsing ".actor | avg(.actor_id)"
// and pulling the *ast.FuncNode via ast.FindFirstNode gives a real node that
// RenderFuncDefault can render as the inner "avg(`actor_id`)".
func TestRenderFuncAvg_versionCast(t *testing.T) {
	d := &driveri{}
	r := d.Renderer()
	dl := d.Dialect()

	a, err := ast.Parse(lg.Discard(), ".actor | avg(.actor_id)")
	require.NoError(t, err)
	fn := ast.FindFirstNode[*ast.FuncNode](a)
	require.NotNil(t, fn)
	require.Equal(t, "avg", fn.FuncName())

	newCtx := func(semver string) *render.Context {
		return &render.Context{Renderer: r, Dialect: dl, DBSemver: semver}
	}

	testCases := []struct {
		semver   string
		wantFrag string
	}{
		{semver: "v8.0.17", wantFrag: "CAST("}, // MySQL >= 8.0.17 → CAST ... AS DOUBLE
		{semver: "v8.0.36", wantFrag: "CAST("},
		{semver: "v8.0.16", wantFrag: "+ 0e0"}, // MySQL < 8.0.17 → + 0e0
		{semver: "v5.6.51", wantFrag: "+ 0e0"},
		{semver: "v10.4.0", wantFrag: "CAST("},  // MariaDB >= 10.4.0 → CAST ... AS DOUBLE
		{semver: "v10.3.39", wantFrag: "+ 0e0"}, // MariaDB < 10.4.0 → + 0e0
		{semver: "", wantFrag: "+ 0e0"},         // unknown → universally valid fallback
	}

	for _, tc := range testCases {
		t.Run(tc.semver, func(t *testing.T) {
			got, err := renderFuncAvg(newCtx(tc.semver), fn)
			require.NoError(t, err)
			require.Contains(t, got, tc.wantFrag, "semver %s → %q", tc.semver, got)
			if tc.wantFrag == "+ 0e0" {
				require.NotContains(t, got, "DOUBLE")
			}
		})
	}
}

// TestRenderFuncJSONValue verifies that a path containing a backslash, which
// quoteString renders as an expression, isn't rendered as the path argument of
// JSON_VALUE on MySQL (gh1915). Any other call is rendered as it is.
func TestRenderFuncJSONValue(t *testing.T) {
	d := &driveri{}
	const (
		mysqlVer = "v9.7.4"
		doc      = "json_value('{}', '$' RETURNING JSON)"
		join     = "CONCAT_WS(SUBSTRING(QUOTE(''''), 2, 1), "
	)

	testCases := []struct {
		name, semver, path, want string
	}{
		{"no_backslash", mysqlVer, `$."Books"`, `json_value('{}', '$."Books"')`},
		{"no_backslash_wildcard", mysqlVer, `$[*]`, `json_value('{}', '$[*]')`},
		{
			"key", mysqlVer, `$."\u0042ooks"`,
			`json_value(json_extract(` + doc + `, ` + join + `'$."', 'u0042ooks"')), '$')`,
		},
		{
			"wildcard", mysqlVer, `$."\u0042"[*]`,
			`json_value(json_extract(` + doc + `, ` + join + `'$."', 'u0042"[*]')), '$[*]')`,
		},
		{
			"range", mysqlVer, `$."\u0042"[0 to last]`,
			`json_value(json_extract(` + doc + `, ` + join + `'$."', 'u0042"[0 to last]')), '$[*]')`,
		},
		{
			"wildcard_in_key", mysqlVer, `$."\"*[0 to 1]"`,
			`json_value(json_extract(` + doc + `, ` + join + `'$."', '"*[0 to 1]"')), '$')`,
		},
		{"mariadb", "v12.3.4", `$."\u0042"`, `json_value('{}', ` + join + `'$."', 'u0042"'))`},
		{"unknown_version", "", `$."\u0042"`, `json_value('{}', ` + join + `'$."', 'u0042"'))`},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			for _, pathArg := range []string{stringz.EncodeStringLiteral(tc.path), "$path"} {
				a, err := ast.Parse(lg.Discard(), `.actor | _json_value("{}", `+pathArg+`)`)
				require.NoError(t, err)
				fn := ast.FindFirstNode[*ast.FuncNode](a)
				require.NotNil(t, fn)

				rc := &render.Context{
					Renderer: d.Renderer(),
					Dialect:  d.Dialect(),
					DBSemver: tc.semver,
					Args:     map[string]string{"path": tc.path},
				}
				got, err := rc.Renderer.Function(rc, fn)
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
			}
		})
	}
}
