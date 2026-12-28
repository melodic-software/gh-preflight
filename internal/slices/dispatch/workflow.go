package dispatch

import (
	"fmt"
	"path"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/melodic-software/gh-preflight/internal/domain"
)

// ParseWorkflowSchema extracts the workflow_dispatch trigger and declared inputs
// from a GitHub Actions workflow YAML document.
func ParseWorkflowSchema(raw []byte, workflowFile string) (domain.WorkflowSchema, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return domain.WorkflowSchema{}, fmt.Errorf("parse workflow YAML %q: %w", workflowFile, err)
	}

	schema := domain.WorkflowSchema{
		File:   workflowFile,
		Inputs: map[string]domain.WorkflowInputSpec{},
	}

	if root.Kind == 0 || len(root.Content) == 0 {
		return schema, nil
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		return schema, nil
	}

	if nameNode := mappingValue(doc, "name"); nameNode != nil && nameNode.Kind == yaml.ScalarNode {
		schema.Name = strings.TrimSpace(nameNode.Value)
	}

	// GitHub Actions allows `on` (YAML 1.2 string) or `true` (if parsed under YAML 1.1 conventions).
	onNode := mappingValue(doc, "on")
	if onNode == nil {
		onNode = mappingValue(doc, "true")
	}
	schema.Dispatchable = parseDispatchTrigger(onNode, schema.Inputs)
	return schema, nil
}

func parseDispatchTrigger(onNode *yaml.Node, inputs map[string]domain.WorkflowInputSpec) bool {
	if onNode == nil {
		return false
	}
	switch onNode.Kind {
	case yaml.ScalarNode:
		return strings.TrimSpace(onNode.Value) == "workflow_dispatch"
	case yaml.SequenceNode:
		for _, item := range onNode.Content {
			if item.Kind == yaml.ScalarNode && strings.TrimSpace(item.Value) == "workflow_dispatch" {
				return true
			}
		}
	case yaml.MappingNode:
		wdNode, found := mappingValueWithPresence(onNode, "workflow_dispatch")
		inputsNode := mappingValue(wdNode, "inputs")
		if inputsNode != nil && inputsNode.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(inputsNode.Content); i += 2 {
				name := strings.TrimSpace(inputsNode.Content[i].Value)
				if name == "" {
					continue
				}
				spec := parseInputSpec(name, inputsNode.Content[i+1])
				inputs[name] = spec
			}
		}
		return found
	}
	return false
}

// NormalizeWorkflowPath returns the workflow filename (for `gh workflow run`)
// and the repo-relative workflow path (`.github/workflows/<file>`).
func NormalizeWorkflowPath(raw string) (workflowName string, repoRelPath string) {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	trimmed = strings.TrimPrefix(trimmed, "./")
	trimmed = strings.TrimPrefix(trimmed, "/")
	if trimmed == "" {
		return "", ""
	}
	if strings.HasPrefix(trimmed, ".github/workflows/") {
		return path.Base(trimmed), trimmed
	}
	return path.Base(trimmed), ".github/workflows/" + path.Base(trimmed)
}

func parseInputSpec(name string, node *yaml.Node) domain.WorkflowInputSpec {
	spec := domain.WorkflowInputSpec{
		Name: name,
	}
	if node == nil || node.Kind != yaml.MappingNode {
		return spec
	}
	if n := mappingValue(node, "description"); n != nil && n.Kind == yaml.ScalarNode {
		spec.Description = strings.TrimSpace(n.Value)
	}
	if n := mappingValue(node, "type"); n != nil && n.Kind == yaml.ScalarNode {
		spec.Type = strings.ToLower(strings.TrimSpace(n.Value))
	}
	if n := mappingValue(node, "required"); n != nil && n.Kind == yaml.ScalarNode {
		spec.Required = strings.EqualFold(strings.TrimSpace(n.Value), "true")
	}
	if n, present := mappingValueWithPresence(node, "default"); present && n != nil && n.Kind == yaml.ScalarNode && n.Tag != "!!null" {
		spec.HasDefault = true
		spec.Default = n.Value
	}
	spec.Options = inputOptions(mappingValue(node, "options"))
	return spec
}

func inputOptions(n *yaml.Node) []string {
	if n == nil || n.Kind != yaml.SequenceNode {
		return nil
	}
	opts := make([]string, 0, len(n.Content))
	for _, item := range n.Content {
		if item.Kind == yaml.ScalarNode {
			opts = append(opts, item.Value)
		}
	}
	return opts
}

func mappingValue(m *yaml.Node, key string) *yaml.Node {
	val, _ := mappingValueWithPresence(m, key)
	return val
}

func mappingValueWithPresence(m *yaml.Node, key string) (*yaml.Node, bool) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, false
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1], true
		}
	}
	return nil, false
}
