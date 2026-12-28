Template for the pages at docs/resources/. Copy everything below the line to docs/resources/<kind>.md.

Rules:
- Use the section order below. Drop the sections that don't apply to the resource, don't leave them empty.
- Put resource specific topics under "Configuration" and name them after the task, e.g. "Configuration from a Secret".
  Don't use generic headings such as "Usage", "Specification" or "Special case".
- Explain a behavior on one page only and link to it from the others.
- Write field names with the full path, e.g. `spec.configSecret`, so the text makes sense without the surrounding page.
- State the default value of every option you describe. If it comes from an operator variable, name the variable.
- Every YAML example must be complete enough to pass `kubectl apply`.
- When a heading is renamed, keep the old anchor above the new heading: <a id="old-anchor"></a>
- Keep "High availability", "Version management", "Resource management" and "Examples" anchors,
  docs/resources/README.md links to them for every resource.
- Field descriptions at api/operator/*/*_types.go should be one or two sentences and link to the section with details.

This file has the .tpl extension, because all the .md files from docs/ are published to docs.victoriametrics.com.
--------------------------------------------------------------------------------
---
weight: <position in the menu>
title: <Kind>
menu:
  docs:
    identifier: operator-cr-<kind>
    parent: operator-cr
    weight: <position in the menu>
aliases:
  - /operator/resources/<kind>/
  - /operator/resources/<kind>/index.html
tags:
  - kubernetes
---
`<Kind>` <one sentence: what it does for the user>.

<What the operator creates for it, and which resources it works with. Two or three sentences.>

| I want to | Go to |
|---|---|
| <task> | [<section>](https://docs.victoriametrics.com/operator/resources/<kind>/#<section>) |

## Quick example

<The smallest manifest that works, the command to check that it works, and the expected output.>

## Configuration

### <Task or configuration source>

### Configuration precedence

<What wins when several sources are set, and what happens when none is set.>

## High availability

## Version management

## Resource management

## Troubleshooting

<Where to look first: status fields with real output. Then symptom, cause and fix.>

| Symptom | Cause | Fix |
|---|---|---|

## Examples

<Complete manifests for common setups, if the sections above don't already have them.>

## Related resources

## API reference

- [<Kind>Spec](https://docs.victoriametrics.com/operator/api/#<version>-<kind>spec)
