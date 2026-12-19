# Unified Resource Forms Framework

All resource Create and Edit flows in the kubeadp dashboard share a single form component per CRD kind, built on top of `FormShell` (`ui/src/components/FormShell.tsx`), `CollapsibleSection`, and `FormSection`.

## Core Principles

1. **One Form per Kind**: Create and Edit pages render the same `<Kind>Form` component with `mode="create"` or `mode="edit"`.
2. **Immutable Fields**: Fields marked immutable by CRD `+kubebuilder:validation:XValidation` rules (for example `Agent.spec.role` and `AgentSession.spec.agentRef`) are editable on Create and rendered read-only with an explanation on Edit.
3. **Collapsible Sections**: Every task-grouped section is a collapsible card with an arrow toggle (`aria-expanded`), keyboard access, and per-kind persistence in `localStorage` (`kubeadp:form-sections:<kind>`). The first visible section opens by default; sections with validation errors auto-expand.
4. **Wide-Screen Navigator & Sticky Action Bar**: `FormShell` provides a sticky section navigator on `lg+` viewports, an `Expand All` / `Collapse All` control, an unsaved-changes `beforeunload` warning, an Edit-mode `Changes (N)` summary before saving, and a sticky `Save` / `Create` + `Cancel` bar.

## Adding a New Kind (Phase 2 Guide)

To add a unified form for another CRD kind (for example `CronJob`, `AgentTemplate`, `Job`, `Project`, or `Team`):

1. **Create `ui/src/components/<Kind>Form.tsx`**:
   - Accept `mode: 'create' | 'edit'`, `initial?: <Kind>`, `namespace?: string`, `onSuccess`, and `onCancel`.
   - Define your form state initialized from `initial` (empty/default values in create mode).
   - Compute `changes: string[]` in edit mode by comparing current state against `initial`.
   - Declare `sections: FormSectionConfig[]` grouped by user task:
     ```tsx
     const sections: FormSectionConfig[] = [
       {
         id: 'section-identity',
         title: 'Identity',
         description: 'Name, namespace, and immutable identifiers.',
         hasError: showValidation && !!errors.name,
         render: () => (/* field controls */),
       },
       // ...
     ];
     ```
   - Render `<FormShell kind="mykind" mode={mode} sections={sections} ... />`.
2. **Reuse Shared Controls**:
   - `Select` / `MultiSelect` for enums and multi-value picks
   - `ReferencePicker` for references (`agent`, `template`, `project`, `team`, `serviceAccount`, `registry`, `secret`)
   - `ListEditor` for string or keyed lists
   - `ItemEditorTable` for structured collections (contexts, credentials, ports, skills, plugins)
   - `Checkbox` for booleans
3. **Wire Thin Route Pages**:
   - Create page: renders `<KindForm mode="create" ... />`.
   - Edit page: fetches the live resource and renders `<KindForm mode="edit" initial={resource} ... />`.
4. **Add Tests**:
   - Unit tests in `ui/src/components/__tests__/<Kind>Form.test.tsx` verifying create/edit section parity, immutable field read-only state on edit, collapse/expand behavior, and validation auto-expand.
