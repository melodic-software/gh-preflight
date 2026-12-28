package issue

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

// ItemRef represents a reference to either another local plan item or an existing external issue number.
type ItemRef struct {
	LocalID        string
	ExternalNumber int
}

// PlannedTreeItem holds one normalized plan item with parsed references.
type PlannedTreeItem struct {
	Item       domain.IssueTreeItem
	Parent     *ItemRef
	BlockedBy  []ItemRef
	InputIndex int
}

// OrderedPlan is the validated, topologically sorted execution plan for `issue tree`.
type OrderedPlan struct {
	Order []string
	Items map[string]PlannedTreeItem
}

// BuildTreePlan validates item IDs, parent & blocked_by references, acyclicity, and returns
// a deterministic topological creation order (parents and blockers precede dependents).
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

	// Pass 2: parse parent and blocked_by references and build dependency edges (dep -> dependent).
	depsOf := make(map[string][]string, len(itemsByID))
	dependents := make(map[string][]string, len(itemsByID))
	inDegree := make(map[string]int, len(itemsByID))
	for id := range itemsByID {
		inDegree[id] = 0
	}

	addEdge := func(depID string, targetID string) {
		for _, existing := range depsOf[targetID] {
			if existing == depID {
				return
			}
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

	// Pass 1: validate unique, non-empty IDs.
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

func resolveDependencies(plan domain.IssueTreePlan, itemsByID map[string]PlannedTreeItem, addEdge func(string, string)) []domain.Diagnostic {
	var diags []domain.Diagnostic
	for _, raw := range plan.Items {
		id := strings.TrimSpace(raw.ID)
		planned := itemsByID[id]

		if parentRaw := strings.TrimSpace(raw.Parent); parentRaw != "" {
			ref, ok := resolveItemRef(parentRaw, itemsByID)
			if !ok {
				diags = append(diags, domain.Diagnostic{
					CheckID:     CheckID,
					Rule:        RuleUnknownReference,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("Item %q references unknown parent %q.", id, parentRaw),
					Remediation: "Reference another item's `id` in the plan or an existing issue number (e.g. '#42').",
				})
			} else if ref.LocalID == id {
				diags = append(diags, domain.Diagnostic{
					CheckID:     CheckID,
					Rule:        RuleSelfReference,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("Item %q cannot declare itself as its own parent.", id),
					Remediation: "Remove the self-referential `parent` edge.",
				})
			} else {
				refCopy := ref
				planned.Parent = &refCopy
				if ref.LocalID != "" {
					addEdge(ref.LocalID, id)
				}
			}
		}

		for _, blockerRaw := range raw.BlockedBy {
			b := strings.TrimSpace(blockerRaw)
			if b == "" {
				continue
			}
			ref, ok := resolveItemRef(b, itemsByID)
			if !ok {
				diags = append(diags, domain.Diagnostic{
					CheckID:     CheckID,
					Rule:        RuleUnknownReference,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("Item %q references unknown blocked_by target %q.", id, b),
					Remediation: "Reference another item's `id` in the plan or an existing issue number (e.g. '#42').",
				})
				continue
			}
			if ref.LocalID == id {
				diags = append(diags, domain.Diagnostic{
					CheckID:     CheckID,
					Rule:        RuleSelfReference,
					Severity:    domain.SeverityError,
					Message:     fmt.Sprintf("Item %q cannot be blocked by itself.", id),
					Remediation: "Remove the self-referential `blocked_by` edge.",
				})
				continue
			}
			planned.BlockedBy = append(planned.BlockedBy, ref)
			if ref.LocalID != "" {
				addEdge(ref.LocalID, id)
			}
		}

		itemsByID[id] = planned
	}
	return diags
}

func orderPlan(itemsByID map[string]PlannedTreeItem, inDegree map[string]int, dependents, depsOf map[string][]string) (OrderedPlan, []domain.Diagnostic) {
	// Pass 3: deterministic Kahn's topological sort (tie-broken by original plan input order).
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

func findCyclePath(items map[string]PlannedTreeItem, depsOf map[string][]string) []string {
	ids := make([]string, 0, len(items))
	for id := range items {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		return items[ids[i]].InputIndex < items[ids[j]].InputIndex
	})

	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	color := make(map[string]int, len(items))
	var stack []string

	var dfs func(node string) []string
	dfs = func(node string) []string {
		color[node] = visiting
		stack = append(stack, node)
		deps := append([]string(nil), depsOf[node]...)
		sort.Strings(deps)
		for _, dep := range deps {
			switch color[dep] {
			case visiting:
				for i, s := range stack {
					if s == dep {
						cycle := append([]string(nil), stack[i:]...)
						cycle = append(cycle, dep)
						return cycle
					}
				}
			case unvisited:
				if found := dfs(dep); len(found) > 0 {
					return found
				}
			}
		}
		stack = stack[:len(stack)-1]
		color[node] = visited
		return nil
	}

	for _, id := range ids {
		if color[id] == unvisited {
			if found := dfs(id); len(found) > 0 {
				return found
			}
		}
	}
	return nil
}
