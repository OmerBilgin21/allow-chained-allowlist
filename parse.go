package main

import (
	"bytes"
	"errors"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

const maxScriptDepth = 4

type Call struct {
	Assigns []string
	Tokens  []string
	Display string
	Dynamic bool
}

type WriteTarget struct {
	Target string
	Static bool
}

type Parsed struct {
	Calls  []Call
	Writes []WriteTarget
	Issues []Issue
}

var shellInterpreters = map[string]bool{
	"sh":   true,
	"bash": true,
	"zsh":  true,
	"dash": true,
}

func ParseCommand(command string) (Parsed, error) {
	return parseScript(command)
}

func parseScript(script string) (Parsed, error) {
	file, err := syntax.NewParser().Parse(strings.NewReader(script), "")
	if err != nil {
		return Parsed{}, err
	}

	a := newAnalyser()
	a.walkStmts(file.Stmts)

	if a.err != nil {
		return Parsed{}, a.err
	}

	a.parsed.Issues = a.finalize()

	return a.parsed, nil
}

func (a *analyser) walkStmts(stmts []*syntax.Stmt) {
	for _, stmt := range stmts {
		if a.err != nil {
			return
		}
		a.walkStmt(stmt)
	}
}

func (a *analyser) walkStmt(stmt *syntax.Stmt) {
	if a.err != nil || stmt == nil {
		return
	}

	clauseBody := 0

	if stmt.Cmd != nil {
		if stmt.Background || stmt.Coprocess || stmt.Disown {
			clauseBody = a.walkChildCommand(stmt.Cmd)
		} else {
			clauseBody = a.walkCommand(stmt.Cmd)
		}
	}

	for _, redirect := range stmt.Redirs {
		a.walkRedirect(redirect, stmt.Cmd, clauseBody)
	}
}

func (a *analyser) walkChildCommand(cmd syntax.Command) int {
	saved := a.record
	a.record = false
	id := a.walkCommand(cmd)
	a.record = saved

	return id
}

func (a *analyser) walkChildStmt(stmt *syntax.Stmt) {
	saved := a.record
	a.record = false
	a.walkStmt(stmt)
	a.record = saved
}

func (a *analyser) walkChildStmts(stmts []*syntax.Stmt) {
	saved := a.record
	a.record = false
	a.walkStmts(stmts)
	a.record = saved
}

func (a *analyser) walkCommand(cmd syntax.Command) int {
	if a.err != nil {
		return 0
	}

	switch cmd := cmd.(type) {
	case *syntax.CallExpr:
		a.walkCallExpr(cmd)
	case *syntax.DeclClause:
		a.walkDeclClause(cmd)
	case *syntax.LetClause:
		a.walkLetClause(cmd)
	case *syntax.BinaryCmd:
		a.walkBinaryCmd(cmd)
	case *syntax.Subshell:
		a.walkChildStmts(cmd.Stmts)
	case *syntax.Block:
		a.walkStmts(cmd.Stmts)
	case *syntax.IfClause:
		return a.walkIfClause(cmd)
	case *syntax.WhileClause:
		return a.walkWhileClause(cmd)
	case *syntax.ForClause:
		return a.walkForClause(cmd)
	case *syntax.CaseClause:
		a.walkCaseClause(cmd)
	case *syntax.FuncDecl:
		a.walkFuncDecl(cmd)
	case *syntax.TimeClause:
		a.walkStmt(cmd.Stmt)
	case *syntax.TestClause:
		a.walkTestExpr(cmd.X)
	case *syntax.CoprocClause:
		a.walkStmt(cmd.Stmt)
	}

	return 0
}

func (a *analyser) walkBinaryCmd(cmd *syntax.BinaryCmd) {
	if cmd.Op == syntax.Pipe || cmd.Op == syntax.PipeAll {
		a.walkChildStmt(cmd.X)
		a.walkChildStmt(cmd.Y)
		return
	}

	a.walkStmt(cmd.X)
	a.walkStmt(cmd.Y)
}

func (a *analyser) walkIfClause(cmd *syntax.IfClause) int {
	id := a.newBody()
	saved := a.body
	a.body = id
	a.walkStmts(cmd.Cond)
	a.walkStmts(cmd.Then)
	a.body = saved

	if cmd.Else != nil {
		a.walkIfClause(cmd.Else)
	}

	return id
}

func (a *analyser) walkWhileClause(cmd *syntax.WhileClause) int {
	id := a.newBody()
	saved := a.body
	a.body = id
	a.loops = append(a.loops, loopEntry{ID: id})
	a.walkStmts(cmd.Cond)
	a.walkStmts(cmd.Do)
	a.loops = a.loops[:len(a.loops)-1]
	a.body = saved

	return id
}

func (a *analyser) walkForClause(cmd *syntax.ForClause) int {
	id := a.newBody()
	saved := a.body
	a.body = id
	name := ""

	if iter, ok := cmd.Loop.(*syntax.WordIter); ok {
		name = a.walkWordIter(iter, id)
	}

	a.loops = append(a.loops, loopEntry{Name: name, ID: id})
	a.walkStmts(cmd.Do)
	a.loops = a.loops[:len(a.loops)-1]
	a.body = saved

	return id
}

func (a *analyser) walkWordIter(iter *syntax.WordIter, id int) string {
	name := ""

	if iter.Name != nil {
		name = iter.Name.Value
		a.addWrite(varWrite{
			Name: name, Kind: writeLoop, Display: name,
			Seq: a.nextSeq(), Body: id, Depth: a.depth,
		})
	}

	for _, item := range iter.Items {
		a.walkLoopListItem(item)
	}

	return name
}

func (a *analyser) walkLoopListItem(word *syntax.Word) {
	if value, static := wordValue(word); static && strings.HasPrefix(value, "-") {
		a.addIssue(Issue{
			Tier: tierDenyForm, Priority: prioPassFlag, Seq: a.nextSeq(),
			Reason: "a loop list word starting with - reads as a flag to the command inside, " +
				"so pass the flag directly to the command: " + printNode(word),
		})
	}

	out := a.expandWord(word, roleLoopList)

	for _, run := range out.deferred {
		run()
	}
}

func (a *analyser) walkCaseClause(cmd *syntax.CaseClause) {
	a.walkWordSubsts(cmd.Word)

	for _, item := range cmd.Items {
		for _, pattern := range item.Patterns {
			a.walkWordSubsts(pattern)
		}

		id := a.newBody()
		saved := a.body
		a.body = id
		a.walkStmts(item.Stmts)
		a.body = saved
	}
}

func (a *analyser) walkFuncDecl(cmd *syntax.FuncDecl) {
	id := a.newBody()
	saved := a.body
	a.body = id
	a.walkStmt(cmd.Body)
	a.body = saved
}

func (a *analyser) walkTestExpr(expr syntax.TestExpr) {
	switch expr := expr.(type) {
	case *syntax.BinaryTest:
		a.walkTestExpr(expr.X)
		a.walkTestExpr(expr.Y)
	case *syntax.UnaryTest:
		a.walkTestExpr(expr.X)
	case *syntax.ParenTest:
		a.walkTestExpr(expr.X)
	case *syntax.Word:
		a.walkWordSubsts(expr)
	}
}

func (a *analyser) walkWordSubsts(word *syntax.Word) {
	for _, part := range word.Parts {
		switch part := part.(type) {
		case *syntax.DblQuoted:
			for _, inner := range part.Parts {
				a.walkSubstPart(inner)
			}
		case *syntax.ArithmExp:
			a.walkArithmCalls(part.X)
		default:
			a.walkSubstPart(part)
		}
	}
}

func (a *analyser) walkSubstPart(part syntax.WordPart) {
	switch part := part.(type) {
	case *syntax.CmdSubst:
		a.walkChildStmts(part.Stmts)
	case *syntax.ProcSubst:
		a.walkChildStmts(part.Stmts)
	}
}

func (a *analyser) walkArithmCalls(expr syntax.ArithmExpr) {
	switch expr := expr.(type) {
	case *syntax.Word:
		a.walkWordSubsts(expr)
	case *syntax.BinaryArithm:
		a.walkArithmCalls(expr.X)
		a.walkArithmCalls(expr.Y)
	case *syntax.UnaryArithm:
		a.walkArithmCalls(expr.X)
	case *syntax.ParenArithm:
		a.walkArithmCalls(expr.X)
	case *syntax.FlagsArithm:
		a.walkArithmCalls(expr.X)
	}
}

func (a *analyser) walkRedirect(redirect *syntax.Redirect, cmd syntax.Command, clauseBody int) {
	if target, ok := writeTarget(redirect); ok {
		a.parsed.Writes = append(a.parsed.Writes, target)
	}

	switch redirect.Op {
	case syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
		for _, name := range readNames(cmd) {
			a.addWrite(varWrite{
				Name: name, Kind: writeWriter, Display: "read " + name,
				Seq: a.nextSeq(), Body: a.body, Depth: a.depth, Loop: clauseBody,
			})
		}
	}

	a.walkWordSubsts(redirect.Word)

	if redirect.Hdoc != nil {
		a.walkWordSubsts(redirect.Hdoc)
	}
}

func readNames(cmd syntax.Command) []string {
	if cmd == nil {
		return nil
	}

	names := []string{}

	syntax.Walk(cmd, func(node syntax.Node) bool {
		if len(names) > 0 {
			return false
		}

		call, ok := node.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}

		name, static := wordValue(call.Args[0])
		if !static || name != "read" {
			return true
		}

		for _, word := range call.Args[1:] {
			value, ok := wordValue(word)
			if ok && value != "" && !strings.HasPrefix(value, "-") {
				names = append(names, value)
			}
		}

		return false
	})

	return names
}

func (a *analyser) walkCallExpr(node *syntax.CallExpr) {
	if len(node.Args) == 0 {
		for _, assign := range node.Assigns {
			a.walkAssignValueCalls(assign)
			a.recordAssignment(assign)
		}
		return
	}

	tokens := []string{}
	dynamic := false
	pending := []pendingIssue{}
	deferred := []func(){}

	for index, word := range node.Args {
		out := a.expandWord(word, roleArg)
		if index == 0 {
			dynamic = !out.static
		}
		tokens = append(tokens, out.token)
		pending = append(pending, out.pending...)
		deferred = append(deferred, out.deferred...)
	}

	if script, ok := inlineScript(tokens, node.Args); ok {
		a.walkAssignCalls(node.Assigns)
		a.walkInline(script, node.Assigns)
		return
	}

	call := Call{Display: printNode(node), Tokens: tokens, Dynamic: dynamic}

	for _, assign := range node.Assigns {
		call.Assigns = append(call.Assigns, printNode(assign))
	}

	a.parsed.Calls = append(a.parsed.Calls, call)
	a.writerFromCall(tokens, call.Display)

	for _, item := range pending {
		a.addIssue(item.issue(call))
	}

	a.walkAssignCalls(node.Assigns)

	for _, run := range deferred {
		run()
	}
}

func (a *analyser) walkInline(script string, assigns []*syntax.Assign) {
	if a.err != nil {
		return
	}

	if a.depth+1 > maxScriptDepth {
		a.err = errors.New("shell -c nesting is too deep")
		return
	}

	file, err := syntax.NewParser().Parse(strings.NewReader(script), "")
	if err != nil {
		a.err = err
		return
	}

	savedTable, savedDepth := a.table, a.depth
	a.depth++
	table := &varTable{Depth: a.depth, Names: map[string]*varInfo{}}
	a.tables = append(a.tables, table)
	a.table = table

	for _, assign := range assigns {
		a.seedAssign(assign)
	}

	a.walkStmts(file.Stmts)

	a.table, a.depth = savedTable, savedDepth
}

func (a *analyser) seedAssign(assign *syntax.Assign) {
	if assign.Name == nil || assign.Value == nil {
		return
	}

	write := varWrite{
		Name: assign.Name.Value, Kind: writeSeed, Display: printNode(assign),
		Seq: a.nextSeq(), Body: a.body, Depth: a.depth,
	}

	if value, static := wordValue(assign.Value); static {
		write.Class = classKnown
		write.Value = value
	} else {
		write.Class = classUnknown
	}

	a.addWrite(write)
}

func (a *analyser) walkAssignCalls(assigns []*syntax.Assign) {
	for _, assign := range assigns {
		a.walkAssignValueCalls(assign)
	}
}

func (a *analyser) walkAssignValueCalls(assign *syntax.Assign) {
	if assign.Value != nil {
		a.walkWordSubsts(assign.Value)
	}

	if assign.Array != nil {
		for _, elem := range assign.Array.Elems {
			if elem.Value != nil {
				a.walkWordSubsts(elem.Value)
			}
			a.walkArithmCalls(elem.Index)
		}
	}

	a.walkArithmCalls(assign.Index)
}

func (a *analyser) recordAssignment(assign *syntax.Assign) {
	if !a.record || assign.Name == nil {
		return
	}

	write := varWrite{
		Name: assign.Name.Value, Display: printNode(assign),
		Seq: a.nextSeq(), Body: a.body, Depth: a.depth,
	}

	switch {
	case assign.Append:
		write.Kind = writeAppend
	case assign.Array != nil:
		write.Kind = writeArray
	case assign.Index != nil:
		write.Kind = writeIndex
	default:
		write.Kind = writePlain
		if assign.Value != nil {
			out := a.expandWord(assign.Value, roleAssign)
			write.Class = out.class
			write.Value = out.value
			write.AmbText = out.amb
		}
	}

	a.addWrite(write)
}

func (a *analyser) writerFromCall(tokens []string, display string) {
	if len(tokens) == 0 {
		return
	}

	switch tokens[0] {
	case "printf":
		for index := 1; index+1 < len(tokens); index++ {
			if tokens[index] == "-v" {
				a.recordWriter(tokens[index+1], display)
				return
			}
		}
	case "mapfile", "readarray":
		for _, token := range tokens[1:] {
			if !strings.HasPrefix(token, "-") {
				a.recordWriter(token, display)
				return
			}
		}
	case "getopts":
		if len(tokens) >= 3 {
			a.recordWriter(tokens[len(tokens)-1], display)
		}
	case "unset":
		for _, token := range tokens[1:] {
			if token == "--" {
				continue
			}
			a.addWrite(varWrite{
				Name: token, Kind: writeUnset, Display: display,
				Seq: a.nextSeq(), Body: a.body, Depth: a.depth,
			})
		}
	}
}

func (a *analyser) walkDeclClause(node *syntax.DeclClause) {
	call := buildDeclCall(node)
	a.parsed.Calls = append(a.parsed.Calls, call)
	a.walkAssignCalls(node.Assigns)

	nameref := false

	for _, assign := range node.Args {
		if assign.Name != nil || assign.Value == nil {
			continue
		}
		if value, static := wordValue(assign.Value); static && isNameFlag(value) {
			nameref = true
		}
	}

	involved := []string{}

	for _, assign := range node.Args {
		if assign.Name == nil || assign.Naked {
			continue
		}

		a.walkAssignValueCalls(assign)
		a.recordWriter(assign.Name.Value, call.Display)

		if nameref {
			involved = append(involved, assign.Name.Value)
			if name, ok := plainWordName(assign.Value); ok {
				involved = append(involved, name)
			}
		}
	}

	if nameref && len(involved) > 0 {
		a.namerefs = append(a.namerefs, namerefRec{Names: involved, Display: call.Display})
	}
}

func (a *analyser) walkLetClause(node *syntax.LetClause) {
	display := printNode(node)

	for _, expr := range node.Exprs {
		a.walkArithmCalls(expr)

		bin, ok := expr.(*syntax.BinaryArithm)
		if !ok || !isAssignArithmOp(bin.Op) {
			continue
		}

		word, ok := bin.X.(*syntax.Word)
		if !ok {
			continue
		}

		if name, ok := plainWordName(word); ok {
			a.recordWriter(name, display)
		}
	}
}

type wordRole int

const (
	roleArg wordRole = iota
	roleAssign
	roleLoopList
)

const (
	fixNone = iota
	fixQuote
	fixAmb
)

type pendingIssue struct {
	Seq       int
	Tier      int
	Priority  int
	Head      string
	WordToken string
	Fix       string
	FixMode   int
	AmbText   string
}

func (item pendingIssue) issue(call Call) Issue {
	reason := item.Head + call.Display

	if item.FixMode != fixNone {
		tokens := make([]string, 0, len(call.Tokens))
		replaced := false

		for _, token := range call.Tokens {
			if !replaced && token == item.WordToken {
				tokens = append(tokens, item.fixedToken())
				replaced = true
				continue
			}
			tokens = append(tokens, token)
		}

		reason += "\ncorrected: " +
			strings.Join(append(append([]string{}, call.Assigns...), tokens...), " ")
	}

	return Issue{Tier: item.Tier, Priority: item.Priority, Seq: item.Seq, Reason: reason}
}

func (item pendingIssue) fixedToken() string {
	switch item.FixMode {
	case fixQuote:
		return strings.Replace(item.WordToken, item.Fix, `"`+item.Fix+`"`, 1)
	case fixAmb:
		return strings.Replace(item.WordToken, item.Fix, item.AmbText, 1)
	}

	return item.WordToken
}

type wordOut struct {
	token    string
	static   bool
	class    varClass
	value    string
	amb      string
	pending  []pendingIssue
	deferred []func()
}

type wordState struct {
	builder  strings.Builder
	amb      strings.Builder
	static   bool
	unknown  bool
	ambient  bool
	display  string
	role     wordRole
	pending  []pendingIssue
	deferred []func()
}

func (a *analyser) expandWord(word *syntax.Word, role wordRole) wordOut {
	state := &wordState{static: true, role: role, display: printNode(word)}
	a.expandParts(word.Parts, false, state)

	out := wordOut{static: state.static, pending: state.pending, deferred: state.deferred}

	if state.static {
		out.token = state.builder.String()
	} else {
		out.token = printNode(word)
	}

	if role == roleAssign {
		switch {
		case state.unknown:
			out.class = classUnknown
		case state.ambient:
			out.class = classAmbient
			out.amb = state.amb.String()
		default:
			out.class = classKnown
			out.value = state.builder.String()
		}
	}

	return out
}

func (a *analyser) expandParts(parts []syntax.WordPart, quoted bool, state *wordState) {
	for _, part := range parts {
		switch part := part.(type) {
		case *syntax.Lit:
			state.builder.WriteString(unescape(part.Value, quoted))
			state.amb.WriteString(unescape(part.Value, quoted))
		case *syntax.SglQuoted:
			if part.Dollar {
				state.static = false
				state.unknown = true
			} else {
				state.builder.WriteString(part.Value)
				state.amb.WriteString(part.Value)
			}
		case *syntax.DblQuoted:
			a.expandParts(part.Parts, true, state)
		case *syntax.ParamExp:
			a.expandParam(part, quoted, state)
		case *syntax.CmdSubst:
			state.static = false
			state.unknown = true
			node := part
			state.deferred = append(state.deferred, func() { a.walkChildStmts(node.Stmts) })
		case *syntax.ArithmExp:
			state.static = false
			state.unknown = true
			expr := part.X
			state.deferred = append(state.deferred, func() { a.walkArithmCalls(expr) })
		case *syntax.ProcSubst:
			state.static = false
			state.unknown = true
			node := part
			state.deferred = append(state.deferred, func() { a.walkChildStmts(node.Stmts) })
		case *syntax.ExtGlob:
			state.static = false
		}
	}
}

func (a *analyser) expandParam(part *syntax.ParamExp, quoted bool, state *wordState) {
	if part.Param == nil {
		state.static = false
		return
	}

	name := part.Param.Value
	src := printNode(part)

	if part.Exp != nil && isParamAssignOp(part.Exp.Op) {
		seq := a.nextSeq()
		a.addWrite(varWrite{
			Name: name, Kind: writeWriter, Display: src, SameSeq: true,
			Seq: seq, Body: a.body, Depth: a.depth, Loop: a.currentLoop(),
		})
		a.recordUse(name, seq)
		state.static = false
		return
	}

	info := a.table.Names[name]
	a.recordUse(name, a.nextSeq())

	if info == nil {
		state.static = false
		if state.role == roleAssign {
			state.ambient = true
			state.amb.WriteString(src)
		}
		return
	}

	if a.activeLoop(name) {
		state.static = false
		state.unknown = true
		return
	}

	if !paramIsSimple(part) {
		state.static = false
		if state.role == roleArg {
			state.pending = append(state.pending, pendingIssue{
				Seq: a.seq, Tier: tierAsk,
				Head: "the expansion of " + name + " cannot be computed by the engine: ",
			})
		}
		return
	}

	if hasLoopWrite(info) {
		state.static = false
		a.loopValueIssue(name, state)
		return
	}

	class, value, amb := plainClass(info)

	switch state.role {
	case roleAssign:
		a.assignParamValue(value, amb, class, state)
	case roleLoopList:
		a.loopListParamIssue(name, class, state)
	default:
		a.argParamIssue(name, src, class, value, amb, quoted, state)
	}
}

func (a *analyser) assignParamValue(value string, amb string, class varClass, state *wordState) {
	switch class {
	case classKnown:
		state.builder.WriteString(value)
		state.amb.WriteString(value)
	case classAmbient:
		state.ambient = true
		state.amb.WriteString(amb)
	default:
		state.unknown = true
	}
}

func (a *analyser) loopListParamIssue(name string, class varClass, state *wordState) {
	switch class {
	case classKnown:
		a.addIssue(Issue{
			Tier: tierDenyForm, Priority: prioLoopList, Seq: a.nextSeq(),
			Reason: "a loop list expands words, so a checked value cannot hide in it; " +
				"write the values directly into the loop list: " + state.display,
		})
	case classAmbient:
		a.addIssue(Issue{
			Tier: tierAmbient, Priority: 0, Seq: a.nextSeq(),
			Reason: name + " is built from environment variables the engine cannot see, " +
				"so reference them directly: " + state.display,
		})
	}
}

func (a *analyser) argParamIssue(
	name string, src string, class varClass, value string, amb string, quoted bool, state *wordState,
) {
	switch class {
	case classKnown:
		if quoted {
			state.builder.WriteString(value)
			state.amb.WriteString(value)
			return
		}
		state.static = false
		state.pending = append(state.pending, pendingIssue{
			Seq: a.seq, Tier: tierDenyForm, Priority: prioNotQuoted,
			Head:      "the expansion of " + name + " is not quoted and may split or glob on any IFS: ",
			WordToken: state.display, Fix: src, FixMode: fixQuote,
		})
	case classAmbient:
		state.static = false
		state.pending = append(state.pending, pendingIssue{
			Seq: a.seq, Tier: tierAmbient,
			Head:      name + " is built from environment variables the engine cannot see, so reference them directly: ",
			WordToken: state.display, Fix: src, FixMode: fixAmb, AmbText: amb,
		})
	default:
		state.static = false
		state.pending = append(state.pending, pendingIssue{
			Seq:       a.seq,
			Tier:      tierAsk,
			Head:      "the value of " + name + " is only known at runtime: ",
			WordToken: state.display,
		})
	}
}

func (a *analyser) loopValueIssue(name string, state *wordState) {
	head := "the loop variable " + name + " keeps its last value after the loop, " +
		"so use the value directly: "

	if state.role == roleArg {
		state.pending = append(state.pending, pendingIssue{
			Seq: a.seq, Tier: tierDenyForm, Priority: prioUseValue,
			Head: head, WordToken: state.display,
		})
		return
	}

	a.addIssue(Issue{
		Tier: tierDenyForm, Priority: prioUseValue, Seq: a.nextSeq(),
		Reason: head + state.display,
	})
}

func hasLoopWrite(info *varInfo) bool {
	for _, write := range info.Writes {
		if write.Kind == writeLoop {
			return true
		}
	}

	return false
}

func plainClass(info *varInfo) (varClass, string, string) {
	plain := 0
	record := varWrite{}

	for _, write := range info.Writes {
		if write.Kind == writePlain || write.Kind == writeSeed {
			plain++
			record = write
		}
	}

	if plain != 1 {
		return classUnknown, "", ""
	}

	return record.Class, record.Value, record.AmbText
}

func paramIsSimple(part *syntax.ParamExp) bool {
	return part.Param != nil && part.Flags == nil &&
		!part.Excl && !part.Length && !part.Width && !part.IsSet &&
		part.Split == syntax.OptUnset && part.GlobSubst == syntax.OptUnset &&
		part.RcExpand == syntax.OptUnset && part.NestedParam == nil &&
		part.Index == nil && len(part.Subscripts) == 0 &&
		len(part.Modifiers) == 0 && part.Slice == nil &&
		part.Repl == nil && part.Names == 0 && part.Exp == nil
}

func isParamAssignOp(op syntax.ParExpOperator) bool {
	switch op {
	case syntax.AssignUnset, syntax.AssignUnsetOrNull, syntax.ErrorUnset, syntax.ErrorUnsetOrNull:
		return true
	}

	return false
}

func isAssignArithmOp(op syntax.BinAritOperator) bool {
	switch op {
	case syntax.Assgn, syntax.AddAssgn, syntax.SubAssgn, syntax.MulAssgn, syntax.QuoAssgn,
		syntax.RemAssgn, syntax.AndAssgn, syntax.OrAssgn, syntax.XorAssgn, syntax.ShlAssgn,
		syntax.ShrAssgn, syntax.AndBoolAssgn, syntax.OrBoolAssgn, syntax.XorBoolAssgn,
		syntax.PowAssgn:
		return true
	}

	return false
}

func isNameFlag(value string) bool {
	return strings.HasPrefix(value, "-") && !strings.HasPrefix(value, "--") &&
		strings.ContainsRune(value[1:], 'n')
}

func plainWordName(word *syntax.Word) (string, bool) {
	if word == nil || len(word.Parts) != 1 {
		return "", false
	}

	lit, ok := word.Parts[0].(*syntax.Lit)
	if !ok || lit.Value == "" {
		return "", false
	}

	return lit.Value, true
}

func inlineScript(tokens []string, args []*syntax.Word) (string, bool) {
	if len(tokens) == 0 || !shellInterpreters[tokens[0]] {
		return "", false
	}

	for index := 1; index < len(args)-1; index++ {
		flag := tokens[index]
		if !strings.HasPrefix(flag, "-") || strings.HasPrefix(flag, "--") ||
			!strings.Contains(flag, "c") {
			continue
		}

		script, static := wordValue(args[index+1])
		return script, static
	}

	return "", false
}

func buildDeclCall(node *syntax.DeclClause) Call {
	call := Call{Display: printNode(node)}

	if node.Variant != nil {
		call.Tokens = append(call.Tokens, node.Variant.Value)
	}
	for _, assign := range node.Args {
		call.Tokens = append(call.Tokens, printNode(assign))
	}
	for _, assign := range node.Assigns {
		call.Tokens = append(call.Tokens, printNode(assign))
	}

	return call
}

func writeTarget(redirect *syntax.Redirect) (WriteTarget, bool) {
	switch redirect.Op {
	case syntax.RdrOut, syntax.AppOut, syntax.RdrInOut, syntax.RdrClob, syntax.AppClob,
		syntax.RdrAll, syntax.RdrAllClob, syntax.AppAll, syntax.AppAllClob:
	case syntax.DplOut:
		value, static := wordValue(redirect.Word)
		if static && (value == "-" || isNumber(value)) {
			return WriteTarget{}, false
		}
	default:
		return WriteTarget{}, false
	}

	value, static := wordValue(redirect.Word)

	return WriteTarget{Target: value, Static: static}, true
}

func wordValue(word *syntax.Word) (string, bool) {
	value := strings.Builder{}

	for _, part := range word.Parts {
		switch part := part.(type) {
		case *syntax.Lit:
			value.WriteString(unescape(part.Value, false))
		case *syntax.SglQuoted:
			if part.Dollar {
				return printNode(word), false
			}

			value.WriteString(part.Value)
		case *syntax.DblQuoted:
			for _, inner := range part.Parts {
				lit, ok := inner.(*syntax.Lit)
				if !ok {
					return printNode(word), false
				}

				value.WriteString(unescape(lit.Value, true))
			}
		default:
			return printNode(word), false
		}
	}

	return value.String(), true
}

func unescape(raw string, quoted bool) string {
	if !strings.Contains(raw, `\`) {
		return raw
	}

	out := strings.Builder{}

	for index := 0; index < len(raw); index++ {
		char := raw[index]
		if char != '\\' || index+1 == len(raw) {
			out.WriteByte(char)
			continue
		}

		next := raw[index+1]
		if quoted && !strings.ContainsRune("$`\"\\\n", rune(next)) {
			out.WriteByte(char)
			continue
		}

		if next != '\n' {
			out.WriteByte(next)
		}

		index++
	}

	return out.String()
}

func printNode(node syntax.Node) string {
	buffer := bytes.Buffer{}
	if err := syntax.NewPrinter(syntax.SingleLine(true)).Print(&buffer, node); err != nil {
		return ""
	}

	return strings.TrimSpace(buffer.String())
}

func isNumber(value string) bool {
	if value == "" {
		return false
	}

	for index := 0; index < len(value); index++ {
		if value[index] < '0' || value[index] > '9' {
			return false
		}
	}

	return true
}
