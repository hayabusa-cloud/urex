// ©Hayabusa Cloud Co., Ltd. 2026. All rights reserved.
// Use of this source code is governed by a MIT-style license in LICENSE.

package main

import (
	_ "embed"
	"fmt"
	"go/ast"
	"go/token"
)

//go:embed descriptor_binding.lean.in
var descriptorBindingProof string

// The declaration digests cover the owner guard, socket-to-Conn conversion,
// resident address, queue-head selection and ordering of these effects.
func descriptorBindingSource(decls map[string]ast.Node) (string, error) {
	connect, connecting := decls["*Runtime.Connect"].(*ast.FuncDecl)
	attach, attaching := decls["*Runtime.attachEndpoint"].(*ast.FuncDecl)
	send, sending := decls["*Framed.send"].(*ast.FuncDecl)
	written, completing := decls["*Framed.written"].(*ast.FuncDecl)
	borrow, borrowing := decls["*Framed.Borrow"].(*ast.FuncDecl)
	if !connecting || !attaching || !sending || !completing || !borrowing {
		return "", fmt.Errorf("missing outbound descriptor path")
	}
	admit, err := receiveCall(connect, "r.opts.Policy.admit", 1)
	if err != nil || syntax(admit.Args[0]) != "Admission{Conn: -1, Listener: -1, Outbound: true}" {
		return "", fmt.Errorf("unrecognized outbound admission")
	}
	body := attach.Body.List
	writes := len(body) == 3 && syntax(body[2]) == "endpoint.owner.slots[endpoint.slot].admission.Conn = conn"
	if writes {
		attach.Body.List = body[:2]
	} else if len(body) != 2 {
		return "", fmt.Errorf("unrecognized outbound descriptor writeback")
	}

	conn, err := localDefinition(send, "conn")
	if err != nil || syntax(conn.Rhs[0]) != "c.endpoint.owner.slots[c.endpoint.slot].admission.Conn" {
		return "", fmt.Errorf("unexpected framed SEND descriptor source")
	}
	route, err := receiveCall(send, "f.runtime.rememberRoute", 3)
	if err != nil || syntax(route.Args[0]) != "tok" || syntax(route.Args[1]) != "runtimeRouteSend" {
		return "", fmt.Errorf("unexpected framed SEND route")
	}
	fd, err := queueOperand(&route.Args[2], "int32(conn)", map[string]string{"int32(conn)": "_fd", "int32(0)": "0"})
	if err != nil {
		return "", err
	}
	// Only the successful, live CQE branch reaches the last addition.
	if len(written.Body.List) < 2 {
		return "", fmt.Errorf("missing framed write progress")
	}
	add, ok := written.Body.List[len(written.Body.List)-2].(*ast.AssignStmt)
	if !ok || add.Tok != token.ADD_ASSIGN || len(add.Lhs) != 1 || syntax(add.Lhs[0]) != "r.offset" || len(add.Rhs) != 1 {
		return "", fmt.Errorf("unexpected framed write progress")
	}
	count, err := queueOperand(&add.Rhs[0], "int(cqe.Res)", map[string]string{"int(cqe.Res)": "_count"})
	if err != nil {
		return "", err
	}
	reset, err := receiveSite(borrow, func(a *ast.AssignStmt) bool {
		return a.Tok == token.ASSIGN && len(a.Lhs) == 6 && len(a.Rhs) == 6 && syntax(a.Lhs[4]) == "r.offset"
	})
	if err != nil {
		return "", err
	}
	initial, err := queueOperand(&reset.Rhs[4], "0", nil)
	if err != nil {
		return "", err
	}
	off, err := localDefinition(send, "off")
	if err != nil {
		return "", err
	}
	start, err := queueOperand(&off.Rhs[0], "r.offset", map[string]string{"r.offset": "_cursor"})
	if err != nil {
		return "", err
	}
	last, ok := written.Body.List[len(written.Body.List)-1].(*ast.IfStmt)
	if !ok {
		return "", fmt.Errorf("missing framed completion boundary")
	}
	equal, ok := last.Cond.(*ast.BinaryExpr)
	if !ok || equal.Op != token.EQL || syntax(equal.X) != "r.offset" {
		return "", fmt.Errorf("unexpected framed completion comparison")
	}
	end, err := queueOperand(&equal.Y, "r.headerLen+r.length", map[string]string{
		"r.headerLen + r.length": "_header + _length", "r.headerLen": "_header",
	})
	if err != nil {
		return "", err
	}
	completion, err := sendDispatchSource(decls, send, written)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(descriptorBindingProof, writes, fd, count, initial, start, end) + completion, nil
}

//go:embed send_dispatch.lean.in
var sendDispatchProof string

// Keep the indexed array and address-taking operation in the reviewed Go
// declaration. Only the subscript varies in the generated interpretation.
func addressedIndex(expr ast.Expr, array string) (*ast.Expr, error) {
	address, ok := expr.(*ast.UnaryExpr)
	if !ok || address.Op != token.AND {
		return nil, fmt.Errorf("expected an address in %s", array)
	}
	index, ok := address.X.(*ast.IndexExpr)
	if !ok || syntax(index.X) != array {
		return nil, fmt.Errorf("expected an index into %s", array)
	}
	return &index.Index, nil
}

func framedRecordSlot(fn *ast.FuncDecl) (string, error) {
	lookup, err := localDefinition(fn, "r")
	if err != nil {
		return "", err
	}
	record, err := addressedIndex(lookup.Rhs[0], "c.records")
	if err != nil {
		return "", err
	}
	return queueOperand(record, "c.head", map[string]string{"c.head": "_head", "c.tail": "_tail"})
}

func sendDispatchSource(decls map[string]ast.Node, send, written *ast.FuncDecl) (string, error) {
	dispatch, ok := decls["*Runtime.handleExtCQE"].(*ast.FuncDecl)
	onSend, found := decls["*Runtime.onSend"].(*ast.FuncDecl)
	if !ok || !found {
		return "", fmt.Errorf("missing runtime SEND dispatch")
	}
	deliver, err := receiveCall(dispatch, "r.onSend", 3)
	if err != nil {
		return "", err
	}
	fd, err := queueOperand(&deliver.Args[2], "route.fd", map[string]string{"route.fd": "_fd"})
	if err != nil {
		return "", err
	}
	call, err := receiveCall(onSend, "r.opts.Framed.written", 2)
	if err != nil {
		return "", err
	}
	resident, err := addressedIndex(call.Args[0], "r.opts.Framed.conns")
	if err != nil {
		return "", err
	}
	slot, err := queueOperand(resident, "state.endpoint.slot", map[string]string{"state.endpoint.slot": "_slot"})
	if err != nil {
		return "", err
	}
	posted, err := framedRecordSlot(send)
	if err != nil {
		return "", err
	}
	head, err := framedRecordSlot(written)
	if err != nil {
		return "", err
	}
	hostMark := func(fn *ast.FuncDecl, original string) (string, error) {
		mark, err := receiveSite(fn, func(a *ast.AssignStmt) bool {
			return a.Tok == token.ASSIGN && len(a.Lhs) == 1 && len(a.Rhs) == 1 && syntax(a.Lhs[0]) == "r.host"
		})
		if err != nil {
			return "", err
		}
		return queueOperand(&mark.Rhs[0], original, map[string]string{"true": "true", "false": "false"})
	}
	onIssue, err := hostMark(send, "true")
	if err != nil {
		return "", err
	}
	onReturn, err := hostMark(written, "false")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(sendDispatchProof, fd, slot, posted, head, onIssue, onReturn), nil
}
