package main

import (
	"sort"
)

const (
	tierDenyForm = iota
	tierAmbient
	tierAsk
)

const (
	prioAlias = iota
	prioDifferentName
	prioRemoves
	prioBeforeThe
	prioNewName
	prioFullValue
	prioUseValue
	prioLoopList
	prioPassFlag
	prioAssignItAs
	prioNotQuoted
)

type Issue struct {
	Tier     int
	Priority int
	Seq      int
	Reason   string
}

type varClass int

const (
	classKnown varClass = iota
	classUnknown
	classAmbient
)

type writeKind int

const (
	writePlain writeKind = iota
	writeAppend
	writeArray
	writeIndex
	writeLoop
	writeSeed
	writeWriter
	writeUnset
)

type varWrite struct {
	Name    string
	Kind    writeKind
	Display string
	Class   varClass
	Value   string
	AmbText string
	SameSeq bool
	Seq     int
	Body    int
	Depth   int
	Loop    int
}

type varUse struct {
	Name  string
	Table *varTable
	Seq   int
	Body  int
	Depth int
	Loop  int
}

type varInfo struct {
	Writes []varWrite
	Uses   []varUse
}

type varTable struct {
	Depth int
	Names map[string]*varInfo
}

type loopEntry struct {
	Name string
	ID   int
}

type namerefRec struct {
	Names   []string
	Display string
}

type analyser struct {
	parsed    Parsed
	err       error
	seq       int
	bodySeq   int
	body      int
	depth     int
	record    bool
	loops     []loopEntry
	tables    []*varTable
	table     *varTable
	allWrites []varWrite
	allUses   []varUse
	namerefs  []namerefRec
	issues    []Issue
}

func newAnalyser() *analyser {
	table := &varTable{Names: map[string]*varInfo{}}
	return &analyser{tables: []*varTable{table}, table: table, record: true}
}

func (a *analyser) nextSeq() int {
	a.seq++
	return a.seq
}

func (a *analyser) newBody() int {
	a.bodySeq++
	return a.bodySeq
}

func (a *analyser) info(name string) *varInfo {
	info, ok := a.table.Names[name]
	if !ok {
		info = &varInfo{}
		a.table.Names[name] = info
	}
	return info
}

func (a *analyser) addWrite(write varWrite) {
	a.info(write.Name).Writes = append(a.info(write.Name).Writes, write)
	a.allWrites = append(a.allWrites, write)
}

func (a *analyser) recordUse(name string, seq int) {
	a.allUses = append(a.allUses, varUse{
		Name: name, Table: a.table, Seq: seq, Body: a.body, Depth: a.depth, Loop: a.currentLoop(),
	})
}

func (a *analyser) recordWriter(name string, display string) {
	if name == "" {
		return
	}
	a.addWrite(varWrite{
		Name: name, Kind: writeWriter, Display: display,
		Seq: a.nextSeq(), Body: a.body, Depth: a.depth,
	})
}

func (a *analyser) addIssue(issue Issue) {
	a.issues = append(a.issues, issue)
}

func (a *analyser) activeLoop(name string) bool {
	for _, entry := range a.loops {
		if entry.Name == name {
			return true
		}
	}
	return false
}

func (a *analyser) currentLoop() int {
	if len(a.loops) == 0 {
		return 0
	}
	return a.loops[len(a.loops)-1].ID
}

func (a *analyser) finalize() []Issue {
	for _, use := range a.allUses {
		info, ok := use.Table.Names[use.Name]
		if !ok {
			continue
		}
		info.Uses = append(info.Uses, use)
	}

	issues := append([]Issue{}, a.issues...)

	for _, table := range a.tables {
		for _, name := range sortedNames(table.Names) {
			issues = append(issues, derivedIssues(name, table.Names[name])...)
		}
	}

	issues = append(issues, namerefIssues(a.namerefs, a.allUses)...)
	issues = append(issues, differentNameIssues(a.allWrites, a.allUses)...)

	sort.SliceStable(issues, func(i, j int) bool {
		left, right := issues[i], issues[j]
		if left.Tier != right.Tier {
			return left.Tier < right.Tier
		}
		if left.Priority != right.Priority {
			return left.Priority < right.Priority
		}
		return left.Seq < right.Seq
	})

	return issues
}

func sortedNames(names map[string]*varInfo) []string {
	list := make([]string, 0, len(names))
	for name := range names {
		list = append(list, name)
	}

	sort.Slice(list, func(i, j int) bool {
		return firstSeq(names[list[i]]) < firstSeq(names[list[j]])
	})

	return list
}

func firstSeq(info *varInfo) int {
	seq := 0
	for _, write := range info.Writes {
		if seq == 0 || write.Seq < seq {
			seq = write.Seq
		}
	}
	for _, use := range info.Uses {
		if seq == 0 || use.Seq < seq {
			seq = use.Seq
		}
	}
	return seq
}

func derivedIssues(name string, info *varInfo) []Issue {
	issues := []Issue{}
	hasUse := len(info.Uses) > 0

	for _, write := range info.Writes {
		if write.Kind == writeAppend || write.Kind == writeArray || write.Kind == writeIndex {
			if hasUse {
				issues = append(issues, Issue{
					Tier: tierDenyForm, Priority: prioFullValue, Seq: write.Seq,
					Reason: "writing " + name + " with +=, arrays or indexes cannot be checked, " +
						"so write the full value in one plain assignment: " + write.Display,
				})
			}
			break
		}
	}

	valueWrites := 0
	second := varWrite{}
	for _, write := range info.Writes {
		if write.Kind != writePlain && write.Kind != writeLoop {
			continue
		}
		valueWrites++
		if valueWrites == 2 {
			second = write
		}
	}
	if hasUse && valueWrites >= 2 {
		issues = append(issues, Issue{
			Tier: tierDenyForm, Priority: prioNewName, Seq: second.Seq,
			Reason: name + " is set more than once, so use a new name for the new value: " + second.Display,
		})
	}

	for _, write := range info.Writes {
		if write.Kind != writePlain || write.Body == 0 {
			continue
		}
		if bodyWriteConflict(info, write) {
			issues = append(issues, Issue{
				Tier: tierDenyForm, Priority: prioBeforeThe, Seq: write.Seq,
				Reason: name + " is written inside a body where it is also written or used outside, " +
					"so assign it before the body, or before its first use in the body: " + write.Display,
			})
			break
		}
	}

	return append(issues, writerIssues(name, info)...)
}

func writerIssues(name string, info *varInfo) []Issue {
	issues := []Issue{}

	for _, write := range info.Writes {
		if write.Kind != writeWriter && write.Kind != writeUnset {
			continue
		}
		if !usedAfter(info, write) {
			continue
		}
		priority, reason := prioAssignItAs, "writing "+name+" with "+write.Display+" cannot be checked, "+
			"so assign it as a plain assignment: "+write.Display
		if write.Kind == writeUnset {
			priority = prioRemoves
			reason = "unset " + name + " removes the plain assignment, and a name may only be set once, " +
				"plainly: " + write.Display
		}
		issues = append(issues, Issue{
			Tier: tierDenyForm, Priority: priority, Seq: write.Seq, Reason: reason,
		})
	}

	return issues
}

func bodyWriteConflict(info *varInfo, write varWrite) bool {
	for _, other := range info.Writes {
		if other.Kind == writeSeed {
			continue
		}
		if other.Body != write.Body {
			return true
		}
	}

	for _, use := range info.Uses {
		if use.Body != write.Body {
			return true
		}
		if use.Seq < write.Seq {
			return true
		}
	}

	return false
}

func usedAfter(info *varInfo, write varWrite) bool {
	for _, use := range info.Uses {
		if use.Seq > write.Seq {
			return true
		}
		if write.SameSeq && use.Seq >= write.Seq {
			return true
		}
		if write.Loop != 0 && use.Loop == write.Loop {
			return true
		}
	}

	return false
}

func namerefIssues(refs []namerefRec, uses []varUse) []Issue {
	issues := []Issue{}

	for _, ref := range refs {
		for _, name := range ref.Names {
			for _, use := range uses {
				if use.Name != name {
					continue
				}
				issues = append(issues, Issue{
					Tier: tierDenyForm, Priority: prioAlias, Seq: 0,
					Reason: "declare -n makes " + name + " an alias, which cannot be checked, " +
						"so use the value directly: " + ref.Display,
				})
				break
			}
		}
	}

	return issues
}

func differentNameIssues(writes []varWrite, uses []varUse) []Issue {
	issues := []Issue{}

	for _, write := range writes {
		if write.Kind == writeSeed || write.Depth == 0 {
			continue
		}
		if outerRecordExists(write, writes, uses) {
			issues = append(issues, Issue{
				Tier: tierDenyForm, Priority: prioDifferentName, Seq: write.Seq,
				Reason: "bash -c starts a new process with its own variables, " +
					"so use a different name in the inner script: " + write.Display,
			})
		}
	}

	return issues
}

func outerRecordExists(write varWrite, writes []varWrite, uses []varUse) bool {
	for _, other := range writes {
		if other.Name == write.Name && other.Depth < write.Depth && other.Kind != writeSeed {
			return true
		}
	}

	for _, use := range uses {
		if use.Name == write.Name && use.Depth < write.Depth {
			return true
		}
	}

	return false
}

func firstIssue(issues []Issue, tier int) (string, bool) {
	for _, issue := range issues {
		if issue.Tier == tier {
			return issue.Reason, true
		}
	}
	return "", false
}
