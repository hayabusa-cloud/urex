// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"go/ast"
	"go/parser"
)

//go:embed decoder_end.lean.in
var decoderEndProof string

// On live input the classifier reads two independent residuals. Pin the
// surrounding terminal transitions, returned sentinel and configuration-only
// reset after extracting the classifier. Compiler binding checks its receiver.
func finishSource(finish, reset *ast.FuncDecl) (string, error) {
	guard, err := receiveSite(finish, func(g *ast.IfStmt) bool {
		return len(g.Body.List) == 2 && syntax(g.Body.List[0]) == "d.terminal = decoderTruncated"
	})
	if err != nil {
		return "", err
	}
	const reviewed = "d.read != 0 || d.remaining != 0"
	check := map[string]string{
		reviewed: "header || payload", "d.read != 0": "header", "d.remaining != 0": "payload",
	}[syntax(guard.Cond)]
	if check == "" {
		return "", fmt.Errorf("unsupported decoder finish guard %s", syntax(guard.Cond))
	}
	guard.Cond, err = parser.ParseExpr(reviewed)
	if err != nil {
		return "", err
	}
	if fmt.Sprintf("%x", sha256.Sum256([]byte(syntax(finish)))) != "01a18c4810d89caf272cd03adf5665661187da372880126a32dd4299e13d5fe1" ||
		fmt.Sprintf("%x", sha256.Sum256([]byte(syntax(reset)))) != "2a7e4c2ca63803f68a50c2a46b8b97b315bb43a5dd699b6744e808c5123626ce" {
		return "", fmt.Errorf("unsupported decoder finish or reset declaration")
	}
	return fmt.Sprintf(`
namespace Urex.Decoder.Source
def truncated (header payload : Bool) : Bool :=
  let _ := (header, payload)
  %s
theorem header_is_truncated : truncated true false = true := by decide
theorem payload_is_truncated : truncated false true = true := by decide
theorem truncation_criterion (h p : Bool) : truncated h p = (h || p) := by cases h <;> cases p <;> decide
end Urex.Decoder.Source
`, check), nil
}

func residentEndSource(decls map[string]ast.Node) (string, error) {
	fn, ok := decls["*Framed.receive"].(*ast.FuncDecl)
	if !ok {
		return "", fmt.Errorf("missing framed receive")
	}
	positive, err := receiveSite(fn, func(g *ast.IfStmt) bool { return syntax(g.Cond) == "cqe.Res > 0" })
	if err != nil {
		return "", err
	}
	onRead, err := actionBeforeReturn(positive, "c.decoder.Reset()")
	if err != nil {
		return "", err
	}
	end, err := receiveSite(fn, func(g *ast.IfStmt) bool {
		return g.Init != nil && syntax(g.Init) == "err := c.decoder.Finish()"
	})
	if err != nil {
		return "", err
	}
	onEnd, err := actionBefore(fn.Body, end, "c.decoder.Reset()")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(decoderEndProof, onRead, onEnd), nil
}
