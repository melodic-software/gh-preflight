package issue

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

type ItemRef struct {
	LocalID        string
	ExternalNumber int
}

type PlannedTreeItem struct {
	Item       domain.IssueTreeItem
	Parent     *ItemRef
	BlockedBy  []ItemRef
	InputIndex int
}

type OrderedPlan struct {
	Order []string
	Items map[string]PlannedTreeItem
}

func BuildTreePlan(plan domain.IssueTreePlan) (OrderedPlan, []domain.Diagnostic) {
	if len(plan.Items) == 0 {
		return OrderedPlan{}, []domain.Diagnostic{
			{
				CheckID:     CheckID,
				Rule:        RuleEmptyItemID,
				Severity:    domain.SeverityError,
				Message:     "Work-item plan contains no items.",
				Remediation: "Add at least one entry under `items`.",
			},
		}
	}

	itemsByID, diags := indexPlanItems(plan)
	if len(diags) > 0 {
		domain.SortDiagnostics(diags)
		return OrderedPlan{}, diags
	}

	depsOf := make(map[string][]string, len(itemsByID))
	dependents := make(map[string][]string, len(itemsByID))
	inDegree := make(map[string]int, len(itemsByID))
	for id := range itemsByID {
		inDegree[id] = 0
	}

	addEdge := func(dep ItemRef, targetID string) {
		depID := dep.LocalID
		if depID == "" || slices.Contains(depsOf[targetID], depID) {
			return
		}
		depsOf[targetID] = append(depsOf[targetID], depID)
		dependents[depID] = append(dependents[depID], targetID)
		inDegree[targetID]++
	}

	diags = resolveDependencies(plan, itemsByID, addEdge)

	if len(diags) > 0 {
		domain.SortDiagnostics(diags)
		return OrderedPlan{}, diags
	}

	return orderPlan(itemsByID, inDegree, dependents, depsOf)
}

func indexPlanItems(plan domain.IssueTreePlan) (map[string]PlannedTreeItem, []domain.Diagnostic) {
	var diags []domain.Diagnostic
	itemsByID := make(map[string]PlannedTreeItem, len(plan.Items))

	for idx, raw := range plan.Items {
		id := strings.TrimSpace(raw.ID)
		if id == "" {
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleEmptyItemID,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("Plan item at index %d is missing a non-empty `id`.", idx),
				Remediation: "Assign a unique `id` to every item in the plan.",
			})
			continue
		}
		if _, dup := itemsByID[id]; dup {
			diags = append(diags, domain.Diagnostic{
				CheckID:     CheckID,
				Rule:        RuleDuplicateItemID,
				Severity:    domain.SeverityError,
				Message:     fmt.Sprintf("Duplicate plan item id %q.", id),
				Remediation: "Ensure every item in `items` has a unique `id`.",
			})
			continue
		}
		raw.ID = id
		itemsByID[id] = PlannedTreeItem{
			Item:       raw,
			InputIndex: idx,
		}
	}
	return itemsByID, diags
}

type edgeKind struct {
	field         string
	target        string
	selfReference string
}

var (
	parentEdge    = edgeKind{field: "parent", target: "parent", selfReference: "declare itself as its own parent"}
	blockedByEdge = edgeKind{field: "blocked_by", target: "blocked_by target", selfReference: "be blocked by itself"}
)

func (kind edgeKind) resolve(id, target string, itemsByID map[string]PlannedTreeItem) (ItemRef, *domain.Diagnostic) {
	ref, ok := resolveItemRef(target, itemsByID)
	if !ok {
		return ItemRef{}, &domain.Diagnostic{
			CheckID:     CheckID,
			Rule:        RuleUnknownReference,
			Severity:    domain.SeverityError,
			Message:     fmt.Sprintf("Item %q references unknown %s %q.", id, kind.target, target),
			Remediation: "Reference another item's `id` in the plan or an existing issue number (e.g. '#42').",
		}
	}
	if ref.LocalID == id {
		return ItemRef{}, &domain.Diagnostic{
			CheckID:     CheckID,
			Rule:        RuleSelfReference,
			Severity:    domain.SeverityError,
			Message:     fmt.Sprintf("Item %q cannot %s.", id, kind.selfReference),
			Remediation: fmt.Sprintf("Remove the self-referential `%s` edge.", kind.field),
		}
	}
	return ref, nil
}

func resolveDependencies(plan domain.IssueTreePlan, itemsByID map[string]PlannedTreeItem, addEdge func(ItemRef, string)) []domain.Diagnostic {
	var diags []domain.Diagnostic
	for _, raw := range plan.Items {
		id := strings.TrimSpace(raw.ID)
		planned := itemsByID[id]

		if parent := strings.TrimSpace(raw.Parent); parent != "" {
			ref, diag := parentEdge.resolve(id, parent, itemsByID)
			if diag == nil {
				planned.Parent = &ref
				addEdge(ref, id)
			} else {
				diags = append(diags, *diag)
			}
		}

		for _, blockerRaw := range raw.BlockedBy {
			blocker := strings.TrimSpace(blockerRaw)
			if blocker == "" {
				continue
			}
			ref, diag := blockedByEdge.resolve(id, blocker, itemsByID)
			if diag != nil {
				diags = append(diags, *diag)
				continue
			}
			planned.BlockedBy = append(planned.BlockedBy, ref)
			addEdge(ref, id)
		}

		itemsByID[id] = planned
	}
	return diags
}

func orderPlan(itemsByID map[string]PlannedTreeItem, inDegree map[string]int, dependents, depsOf map[string][]string) (OrderedPlan, []domain.Diagnostic) {
	ready := make([]string, 0, len(itemsByID))
	for id, deg := range inDegree {
		if deg == 0 {
			ready = append(ready, id)
		}
	}
	sortByInputIndex := func(ids []string) {
		sort.Slice(ids, func(i, j int) bool {
			return itemsByID[ids[i]].InputIndex < itemsByID[ids[j]].InputIndex
		})
	}
	sortByInputIndex(ready)

	order := make([]string, 0, len(itemsByID))
	for len(ready) > 0 {
		current := ready[0]
		ready = ready[1:]
		order = append(order, current)

		for _, next := range dependents[current] {
			inDegree[next]--
			if inDegree[next] == 0 {
				ready = append(ready, next)
				sortByInputIndex(ready)
			}
		}
	}

	if len(order) != len(itemsByID) {
		cyclePath := findCyclePath(itemsByID, depsOf)
		msg := "Dependency cycle detected across `parent` / `blocked_by` edges."
		if len(cyclePath) > 0 {
			msg = fmt.Sprintf("Dependency cycle detected: %s.", strings.Join(cyclePath, " -> "))
		}
		return OrderedPlan{}, []domain.Diagnostic{{
			CheckID:     CheckID,
			Rule:        RuleDependencyCycle,
			Severity:    domain.SeverityError,
			Message:     msg,
			Remediation: "Break the cycle so `parent` and `blocked_by` edges form a DAG.",
		}}
	}

	return OrderedPlan{
		Order: order,
		Items: itemsByID,
	}, nil
}

func resolveItemRef(raw string, items map[string]PlannedTreeItem) (ItemRef, bool) {
	if _, exists := items[raw]; exists {
		return ItemRef{LocalID: raw}, true
	}
	cleaned := strings.TrimPrefix(raw, "#")
	if num, err := strconv.Atoi(cleaned); err == nil && num > 0 {
		return ItemRef{ExternalNumber: num}, true
	}
	return ItemRef{}, false
}

type visitState int

const (
	unvisited visitState = iota
	visiting
	visited
)

type cycleSearch struct {
	depsOf map[string][]string
	state  map[string]visitState
	path   []string
}

func (s *cycleSearch) visit(node string) []string {
	s.state[node] = visiting
	s.path = append(s.path, node)
	for _, dep := range slices.Sorted(slices.Values(s.depsOf[node])) {
		switch s.state[dep] {
		case visiting:
			start := slices.Index(s.path, dep)
			return append(slices.Clone(s.path[start:]), dep)
		case unvisited:
			if cycle := s.visit(dep); cycle != nil {
				return cycle
			}
		}
	}
	s.path = s.path[:len(s.path)-1]
	s.state[node] = visited
	return nil
}

func findCyclePath(items map[string]PlannedTreeItem, depsOf map[string][]string) []string {
	ids := slices.SortedFunc(maps.Keys(items), func(a, b string) int {
		return cmp.Compare(items[a].InputIndex, items[b].InputIndex)
	})
	search := cycleSearch{depsOf: depsOf, state: make(map[string]visitState, len(items))}
	for _, id := range ids {
		if search.state[id] != unvisited {
			continue
		}
		if cycle := search.visit(id); cycle != nil {
			return cycle
		}
	}
	return nil
}
