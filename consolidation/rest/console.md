# Console Inventory & Design Map — `rest` Area

Every non-test file in `ui/src/components`, `ui/src/pages`, `ui/src/forms`, `ui/src/lib`, `ui/src/utils`, and `ui/src/hooks` (**216** `.ts`/`.tsx` files + **2** `.md` docs in `ui/src/forms/` = **218** files; base commit `a220c3d21153`).

## 1. Full File Table

| File | Kind | Lines | Purpose | Pages Using It | REST Data Loaded | State Kept |
|---|---|---:|---|---|---|---|
| `ui/src/pages/AgentDetailPage.tsx` | detail page | 1208 | Detail/status view for AgentDetail. | AgentDetailPage | deleteAgent, getAgent, getAgentYaml (+6) | useState(10), urlParams, useRef(0) |
| `ui/src/pages/AgentMessagingPage.tsx` | detail page | 887 | Copyright Contributors to the kubeadp project | AgentMessagingPage | createPolicy, deletePolicy, getAudit (+4) | useState(3), urlParams, context |
| `ui/src/pages/AgentTemplateDetailPage.tsx` | detail page | 391 | Detail/status view for AgentTemplateDetail. | AgentTemplateDetailPage | deleteAgentTemplate, getAgentTemplate, getAgentTemplateYaml (+1) | useState(2) |
| `ui/src/pages/ConfigPage.tsx` | detail page | 179 | Detail/status view for Config. | ConfigPage | getConfig, getConfigYaml | useState(1) |
| `ui/src/pages/CronJobDetailPage.tsx` | detail page | 555 | Detail/status view for CronJobDetail. | CronJobDetailPage | deleteCronJob, deleteJob, getCronJob (+5) | useState(3) |
| `ui/src/pages/DashboardPage.tsx` | detail page | 504 | Detail/status view for Dashboard. | DashboardPage | getNamespaces, listAgents, listAllAgents (+3) | context |
| `ui/src/pages/JobDetailPage.tsx` | detail page | 675 | Detail/status view for JobDetail. | JobDetailPage | deleteJob, getJob, getJobYaml (+4) | useState(5) |
| `ui/src/pages/LogsPage.tsx` | detail page | 142 | Detail/status view for Logs. | LogsPage | getSystemLogSources, listAgentSessions, listAgents (+1) | context |
| `ui/src/pages/ProjectDetailPage.tsx` | detail page | 573 | Detail/status view for ProjectDetail. | ProjectDetailPage | deleteProject, getProject, getProjectContextContent (+2) | useState(3) |
| `ui/src/pages/RoleDetailPage.tsx` | detail page | 235 | Copyright Contributors to the kubeadp project | RoleDetailPage | deleteClusterRole, deleteRole, getClusterRole (+1) | useState(1), context |
| `ui/src/pages/ShareTerminalPage.tsx` | detail page | 309 | Detail/status view for ShareTerminal. | ShareTerminalPage | fetch:/s/${token}/info | useState(4), WebSocket, useRef(0) |
| `ui/src/pages/TeamDetailPage.tsx` | detail page | 418 | Detail/status view for TeamDetail. | TeamDetailPage | deleteTeam, getTeam, listJobs | useState(1) |
| `ui/src/components/ConfirmDialog.tsx` | dialog | 158 | ConfirmDialog | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentMessagingPage (+28) | — | useRef(0) |
| `ui/src/components/Dialog.tsx` | dialog | 112 | Exports: Dialog | AgentDetailPage, JobDetailPage, TeamDetailPage | — | useRef(0) |
| `ui/src/components/SearchDialog.tsx` | dialog | 301 | Copyright Contributors to the kubeadp project | — | getNamespaces, listAllAgentSessions, listAllAgentTemplates (+5) | useState(3), useRef(0) |
| `ui/src/components/SessionShareDialog.tsx` | dialog | 227 | Exports: SessionShareDialog | AgentDetailPage, TeamDetailPage | deleteSessionShare, getSessionShare, updateSessionShare | useState(8) |
| `ui/src/components/AccessEditor.tsx` | field editor | 191 | Exports: AccessEditor, AccessEditorProps, MAX_ACCESS_ENTRIES | AgentDetailPage, CronJobCreatePage, CronJobEditPage, JobCreatePage (+6) | — | — |
| `ui/src/components/AccessFormSection.tsx` | field editor | 160 | Exports: AccessFormSection, AccessFormSectionProps, useAccessConfirm | AgentDetailPage, CronJobCreatePage, CronJobEditPage, JobCreatePage (+5) | getAccessDiscovery, getAccessRoles | useState(1) |
| `ui/src/components/AgentPicker.tsx` | field editor | 80 | Exports: AgentPicker, useAgent | AgentDetailPage, CronJobCreatePage, CronJobEditPage, JobCreatePage (+3) | listAllAgents | — |
| `ui/src/components/AgentSettings.tsx` | field editor | 651 | Exports: AGENT_SETTINGS_FIELDS, AgentSettings, POD_GROUP | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+1) | example | useState(1) |
| `ui/src/components/Checkbox.tsx` | field editor | 108 | Exports: Checkbox, CheckboxProps | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentMessagingPage (+26) | — | useRef(0) |
| `ui/src/components/CollapsibleSection.tsx` | field editor | 200 | Exports: CollapsibleLevel, CollapsibleSection, CollapsibleSectionProps | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentMessagingPage (+15) | — | useState(2), localStorage |
| `ui/src/components/ConditionsSection.tsx` | field editor | 140 | Exports: ConditionItem, ConditionsSection | AgentDetailPage, JobDetailPage, ProjectDetailPage | — | useState(2) |
| `ui/src/components/CronScheduleEditor.tsx` | field editor | 103 | CronScheduleEditor | CronJobCreatePage, CronJobEditPage | — | — |
| `ui/src/components/DurationInput.tsx` | field editor | 110 | Exports: DurationBase, DurationInput, durationSeconds | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentMessagingPage (+11) | — | useState(1) |
| `ui/src/components/EffortSelect.tsx` | field editor | 18 | Exports: EffortSelect | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentTemplateCreatePage (+10) | — | — |
| `ui/src/components/EngineTermsFields.tsx` | field editor | 57 | Exports: DataSharingField, EngineTermsLink, engineHasTermsScreen | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentTemplateCreatePage (+4) | — | — |
| `ui/src/components/FormField.tsx` | field editor | 29 | Exports: FormField | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentMessagingPage (+16) | — | — |
| `ui/src/components/FormSection.tsx` | field editor | 79 | Exports: FormSection, FormSectionProps | — | — | — |
| `ui/src/components/GitSourceFields.tsx` | field editor | 39 | Exports: gitCloneFields, gitRareCount, gitSourceFields | AgentDetailPage, CronJobCreatePage, CronJobEditPage, JobCreatePage (+5) | — | — |
| `ui/src/components/HindsightMemoryRows.tsx` | field editor | 61 | Exports: HindsightMemoryInfo, HindsightMemoryRows, HindsightMemoryRowsProps | AgentDetailPage, JobDetailPage, TeamDetailPage | — | — |
| `ui/src/components/IdentityFields.tsx` | field editor | 84 | Exports: IdentityFields | ProjectCreatePage, ProjectEditPage, TeamCreatePage, TeamEditPage | — | — |
| `ui/src/components/InstructionsEditor.tsx` | field editor | 60 | Exports: InstructionsEditor, InstructionsEditorProps | AgentDetailPage, CronJobCreatePage, CronJobEditPage, JobCreatePage (+5) | — | — |
| `ui/src/components/LogFilterBar.tsx` | field editor | 306 | Exports: LogFilterBar, LogFilterBarProps | AgentDetailPage, LogsPage | — | useState(4) |
| `ui/src/components/ModelPicker.tsx` | field editor | 79 | Copyright Contributors to the kubeadp project | AgentDetailPage, CronJobCreatePage, CronJobEditPage, JobCreatePage (+3) | getAgentWorkerModels | useState(1) |
| `ui/src/components/MultiSelect.tsx` | field editor | 249 | Exports: MultiSelectOption | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentMessagingPage (+11) | — | useState(2), useRef(0) |
| `ui/src/components/NameField.tsx` | field editor | 104 | Exports: NameField, nameError | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentTemplateCreatePage (+13) | previewObjectName | useState(1) |
| `ui/src/components/NamespaceField.tsx` | field editor | 34 | Exports: NamespaceField | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+6) | getNamespaces | context |
| `ui/src/components/NamespaceSelector.tsx` | field editor | 171 | NamespaceSelector | — | — | useState(2), useRef(0) |
| `ui/src/components/ProjectPicker.tsx` | field editor | 105 | Exports: ProjectPicker | AgentDetailPage, CronJobCreatePage, CronJobEditPage, JobCreatePage (+3) | listProjects | — |
| `ui/src/components/ReferencePicker.tsx` | field editor | 209 | Exports: ReferenceKind, ReferencePicker, ReferencePickerProps | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentMessagingPage (+12) | listAgentTemplates, listAgents, listAllAgentTemplates (+4) | useState(1) |
| `ui/src/components/ResourceFilter.tsx` | field editor | 139 | Exports: FilterButtons, FilterSelect | AgentDetailPage, AgentMessagingPage, AgentTemplatesPage, AgentsPage (+7) | — | urlParams |
| `ui/src/components/RoleRuleRows.tsx` | field editor | 112 | Copyright Contributors to the kubeadp project | RoleCreatePage, RoleDetailPage, RoleEditPage, RolesPage | — | — |
| `ui/src/components/RunInputs.tsx` | field editor | 205 | Exports: INPUT_GROUP, RunInputs, RunInputsSpec | AgentDetailPage, CronJobCreatePage, CronJobEditPage, JobCreatePage (+5) | — | — |
| `ui/src/components/SearchableSelect.tsx` | field editor | 2 | SearchableSelect | — | — | — |
| `ui/src/components/SecretOrValueField.tsx` | field editor | 98 | Exports: SecretOrValueField | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentTemplateCreatePage (+10) | — | useState(1) |
| `ui/src/components/Select.tsx` | field editor | 324 | Exports: SelectOption, SelectProps | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentMessagingPage (+26) | — | useState(3), useRef(0) |
| `ui/src/components/StorageSection.tsx` | field editor | 150 | Exports: StorageSection, StorageSectionProps, persistenceToSpec | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+1) | listStorageClasses | — |
| `ui/src/components/TriSelect.tsx` | field editor | 60 | Copyright Contributors to the kubeadp project | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentTemplateCreatePage (+10) | — | — |
| `ui/src/components/messaging/chips.tsx` | field editor | 217 | Copyright Contributors to the kubeadp project | AgentDetailPage, AgentMessagingPage, TeamDetailPage | — | — |
| `ui/src/components/pod/KeyValueRows.tsx` | field editor | 153 | Exports: KeyValueRows, KeyValueRowsProps | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+1) | — | useState(1) |
| `ui/src/components/pod/LifecycleSection.tsx` | field editor | 65 | Exports: LifecycleSection, LifecycleSectionProps | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+1) | — | — |
| `ui/src/components/pod/PodSpecEditor.tsx` | field editor | 249 | Exports: PodSpecEditor, PodSpecEditorProps | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+1) | — | — |
| `ui/src/components/pod/QuantityInput.tsx` | field editor | 109 | Exports: QuantityInput, QuantityInputProps, QuantityKind | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+1) | — | — |
| `ui/src/components/pod/ResourcesSection.tsx` | field editor | 153 | Exports: ResourcesSection, ResourcesSectionProps | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+1) | — | — |
| `ui/src/components/pod/SchedulingSection.tsx` | field editor | 242 | Exports: SchedulingSection, SchedulingSectionProps | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+1) | — | — |
| `ui/src/components/pod/SecuritySection.tsx` | field editor | 390 | Exports: SecuritySection, SecuritySectionProps | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+1) | — | — |
| `ui/src/components/pod/StructuredField.tsx` | field editor | 214 | Exports: StructuredField, StructuredFieldProps | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+1) | getSchema | useState(3), context, useRef(0) |
| `ui/src/components/pod/SystemContainersSection.tsx` | field editor | 118 | Exports: SystemContainersSection, SystemContainersSectionProps | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+1) | — | — |
| `ui/src/forms/fieldRegistry.ts` | field editor | 56 | Exports: FieldPathBinding, FormFieldRegistry, FormMode | — | — | — |
| `ui/src/forms/specFields.tsx` | field editor | 295 | Exports: SpecFields, countLeaves, getPath | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentTemplateCreatePage (+10) | — | — |
| `ui/src/components/AgentForm.tsx` | form | 477 | Form component (AgentForm, AgentFormProps, HOSTS). | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage | createAgent, getAgentTemplate, listAgentTemplates (+3) | useState(5), context |
| `ui/src/components/AgentTemplateForm.tsx` | form | 327 | Form component (AgentTemplateForm, AgentTemplateFormProps). | AgentTemplateCreatePage, AgentTemplateEditPage | createAgentTemplate, listTeams, patchAgentTemplate | useState(6), context |
| `ui/src/components/ConfigForm.tsx` | form | 442 | Form component (ConfigForm, ConfigFormProps). | ConfigPage | patchConfig | useState(8) |
| `ui/src/components/CronJobForm.tsx` | form | 315 | Form component (CronJobForm, CronJobFormProps). | CronJobCreatePage, CronJobEditPage | createCronJob, patchCronJob | useState(11), context |
| `ui/src/components/JobForm.tsx` | form | 127 | Form component (JobForm, JobFormProps). | JobCreatePage | createJob, getJob | useState(3), urlParams, context |
| `ui/src/components/JobOptionsForm.tsx` | form | 540 | Form component (JobLimitFields, JobMemoryFields, JobOptions). | CronJobCreatePage, CronJobEditPage, JobCreatePage | listProjectRepoBranches, listProjects | useState(2) |
| `ui/src/components/JobSpecForm.tsx` | form | 219 | Form component (JOB_SPEC_FIELDS, JobSpecState, jobSpecErrors). | CronJobCreatePage, CronJobEditPage, JobCreatePage | — | — |
| `ui/src/components/ProjectForm.tsx` | form | 207 | Form component (ProjectForm, ProjectFormProps). | ProjectCreatePage, ProjectEditPage | createProject, patchProject | useState(7), context |
| `ui/src/components/RoleForm.tsx` | form | 347 | Copyright Contributors to the kubeadp project | RoleCreatePage, RoleEditPage | createClusterRole, createRole, getAccessDiscovery (+2) | useState(7), context |
| `ui/src/components/SessionForm.tsx` | form | 577 | Form component (SessionForm, SessionFormProps). | AgentDetailPage, SessionCreatePage, SessionEditPage, TeamDetailPage | createAgentSession, getAgent, patchAgentSession | useState(5), context |
| `ui/src/components/TeamForm.tsx` | form | 131 | Form component (TeamForm, TeamFormProps). | TeamCreatePage, TeamEditPage | createTeam, updateTeam | useState(5), context |
| `ui/src/components/messaging/RuleForm.tsx` | form | 494 | Copyright Contributors to the kubeadp project | AgentMessagingPage | — | useState(12) |
| `ui/src/pages/AgentCreatePage.tsx` | form | 22 | Create wrapper rendering AgentForm. | AgentCreatePage | — | urlParams |
| `ui/src/pages/AgentEditPage.tsx` | form | 53 | Edit wrapper loading Agent and rendering its form. | AgentEditPage | getAgent | — |
| `ui/src/pages/AgentTemplateCreatePage.tsx` | form | 16 | Create wrapper rendering AgentTemplateForm. | AgentTemplateCreatePage | — | — |
| `ui/src/pages/AgentTemplateEditPage.tsx` | form | 43 | Edit wrapper loading AgentTemplate and rendering its form. | AgentTemplateEditPage | getAgentTemplate | — |
| `ui/src/pages/CronJobCreatePage.tsx` | form | 16 | Create wrapper rendering CronJobForm. | CronJobCreatePage | — | — |
| `ui/src/pages/CronJobEditPage.tsx` | form | 43 | Edit wrapper loading CronJob and rendering its form. | CronJobEditPage | getCronJob | — |
| `ui/src/pages/JobCreatePage.tsx` | form | 15 | Create wrapper rendering JobForm. | JobCreatePage | — | — |
| `ui/src/pages/ProjectCreatePage.tsx` | form | 16 | Create wrapper rendering ProjectForm. | ProjectCreatePage | — | — |
| `ui/src/pages/ProjectEditPage.tsx` | form | 43 | Edit wrapper loading Project and rendering its form. | ProjectEditPage | getProject | — |
| `ui/src/pages/RoleCreatePage.tsx` | form | 19 | Copyright Contributors to the kubeadp project | RoleCreatePage | — | urlParams |
| `ui/src/pages/RoleEditPage.tsx` | form | 95 | Copyright Contributors to the kubeadp project | RoleEditPage | getClusterRole, getRole | useState(1), context |
| `ui/src/pages/SessionCreatePage.tsx` | form | 21 | Create wrapper rendering SessionForm. | SessionCreatePage | — | — |
| `ui/src/pages/SessionEditPage.tsx` | form | 44 | Copyright Contributors to the kubeadp project | SessionEditPage | getAgentSession | — |
| `ui/src/pages/TeamCreatePage.tsx` | form | 19 | Create wrapper rendering TeamForm. | TeamCreatePage | — | urlParams |
| `ui/src/pages/TeamEditPage.tsx` | form | 44 | Edit wrapper loading Team and rendering its form. | TeamEditPage | getTeam | — |
| `ui/src/components/messaging/model.ts` | helper | 419 | Copyright Contributors to the kubeadp project | AgentDetailPage, AgentMessagingPage, TeamDetailPage | — | — |
| `ui/src/components/pod/index.ts` | helper | 24 | index | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+1) | — | — |
| `ui/src/components/pod/schemaValidator.ts` | helper | 161 | Exports: OpenAPISchemaNode, YamlValidationError, YamlValidationResult | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentMessagingPage (+31) | — | — |
| `ui/src/components/pod/styles.ts` | helper | 24 | Shared form styling for pod configuration editors. | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+1) | — | — |
| `ui/src/components/pod/types.ts` | helper | 405 | Exports: AgentPodSpec, COMMON_VOLUME_TYPES, CommonVolumeType | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentMessagingPage (+31) | — | — |
| `ui/src/forms/coverage.ts` | helper | 274 | Exports: CRD_KINDS, CrdFieldEntry, CrdFieldKind | — | — | — |
| `ui/src/forms/registry/a2apolicy.ts` | helper | 33 | The Messaging page edits every field of a rule: the sides (team, | — | — | — |
| `ui/src/forms/registry/agent.ts` | helper | 145 | Every Agent .spec path that a dashboard form control renders or preserves. | — | — | — |
| `ui/src/forms/registry/agentsession.ts` | helper | 128 | Exports: agentSessionFieldRegistry | — | — | — |
| `ui/src/forms/registry/agenttemplate.ts` | helper | 136 | Every AgentTemplate .spec path that a dashboard form control renders or | — | — | — |
| `ui/src/forms/registry/cronjob.ts` | helper | 220 | Exports: cronJobFieldRegistry | — | — | — |
| `ui/src/forms/registry/ignoredFields.ts` | helper | 54 | Exports: IGNORED_FIELDS | — | — | — |
| `ui/src/forms/registry/index.ts` | helper | 26 | Exports: FORM_REGISTRIES | — | — | — |
| `ui/src/forms/registry/job.ts` | helper | 107 | Exports: jobFieldRegistry | — | — | — |
| `ui/src/forms/registry/knownGaps.ts` | helper | 56 | Exports: KNOWN_GAPS | — | — | — |
| `ui/src/forms/registry/kubeadpconfig.ts` | helper | 93 | Exports: kubeadpConfigFieldRegistry | — | — | — |
| `ui/src/forms/registry/project.ts` | helper | 203 | Exports: projectFieldRegistry | — | — | — |
| `ui/src/forms/registry/team.ts` | helper | 17 | Exports: teamFieldRegistry | — | — | — |
| `ui/src/forms/spec.ts` | helper | 70 | Exports: filled, jsonObjectError, list | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentTemplateCreatePage (+12) | — | — |
| `ui/src/hooks/useDebounce.ts` | helper | 17 | Copyright Contributors to the kubeadp project | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentTemplateCreatePage (+13) | — | useState(1) |
| `ui/src/hooks/useDropdownPosition.ts` | helper | 87 | Exports: DropdownPosition, DropdownPositionOptions, useDropdownPosition | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentMessagingPage (+28) | — | useState(1) |
| `ui/src/hooks/useFilterState.ts` | helper | 174 | Exports: FilterState, SortOrder, SortState | AgentDetailPage, AgentMessagingPage, AgentTemplatesPage, AgentsPage (+8) | — | useState(1), urlParams |
| `ui/src/hooks/useListAll.ts` | helper | 62 | Copyright Contributors to the kubeadp project | AgentDetailPage, AgentTemplatesPage, AgentsPage, CronJobsPage (+4) | — | useRef(0) |
| `ui/src/hooks/useLogFeed.ts` | helper | 159 | Copyright Contributors to the kubeadp project | AgentDetailPage, LogsPage | — | useState(2), useReducer, useRef(0) |
| `ui/src/lib/conditions.ts` | helper | 144 | Exports: conditionLabel, formatConditionMessage, formatConditionType | AgentDetailPage, AgentTemplateDetailPage, CronJobDetailPage, JobDetailPage (+2) | — | — |
| `ui/src/lib/formStyles.ts` | helper | 18 | The one style of form labels and text boxes. | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentMessagingPage (+25) | — | — |
| `ui/src/lib/menuStyles.ts` | helper | 23 | The open list of every dropdown and suggestion field. | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentMessagingPage (+28) | — | — |
| `ui/src/lib/yaml.ts` | helper | 59 | Exports: ResourceYamlDefaults, resourceToYaml | AgentDetailPage, AgentMessagingPage, ProjectDetailPage, RoleDetailPage (+1) | — | — |
| `ui/src/utils/agent.ts` | helper | 16 | Agent utility functions | — | — | — |
| `ui/src/utils/clipboard.ts` | helper | 18 | Copyright Contributors to the kubeadp project | AgentDetailPage, AgentEditPage, AgentMessagingPage, AgentTemplateDetailPage (+16) | — | — |
| `ui/src/utils/cookies.ts` | helper | 26 | Cookie utility functions for persisting user preferences | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentMessagingPage (+25) | — | — |
| `ui/src/utils/cron.ts` | helper | 113 | Cron expression utilities | CronJobCreatePage, CronJobDetailPage, CronJobEditPage | — | — |
| `ui/src/utils/jobStatus.ts` | helper | 98 | Shared job/session status colors. | AgentDetailPage, CronJobDetailPage, CronJobsPage, DashboardPage (+7) | — | — |
| `ui/src/utils/labels.ts` | helper | 16 | Kubernetes label keys used for filtering | AgentsPage, JobsPage | — | — |
| `ui/src/utils/logFilters.ts` | helper | 294 | Time ranges offered by the filter bar; "all" sends no sinceSeconds. | AgentDetailPage, LogsPage | — | — |
| `ui/src/utils/logState.ts` | helper | 89 | Exports: LogStreamState, LogViewState, resolveLogViewState | JobDetailPage | — | — |
| `ui/src/utils/logStreams.ts` | helper | 236 | Copyright Contributors to the kubeadp project | AgentDetailPage, LogsPage | fetchAgentPodLogText, fetchSystemLogText, getAgentPodLogsUrl (+2) | EventSource |
| `ui/src/utils/logTypes.ts` | helper | 50 | Shared log types for the log screen. A LogLine is one entry of a control-plane | AgentDetailPage, LogsPage | — | — |
| `ui/src/utils/parseLogLine.ts` | helper | 200 | Keys consumed by the fixed columns (time, level, source, object, message) and | AgentDetailPage, LogsPage | — | — |
| `ui/src/utils/roleRoutes.ts` | helper | 23 | Copyright Contributors to the kubeadp project | RoleCreatePage, RoleDetailPage, RolesPage | — | — |
| `ui/src/utils/teamHealth.ts` | helper | 69 | Exports: TeamHealthStatus, TeamHealthView, teamHealth | TeamDetailPage, TeamsPage | — | — |
| `ui/src/utils/templates.ts` | helper | 65 | Exports: TemplateScopeInput, inheritedLabel, templateMismatch | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentTemplateCreatePage (+3) | — | — |
| `ui/src/utils/terminal.ts` | helper | 36 | Exports: TERMINAL_THEME, createXterm | AgentDetailPage, LogsPage, TeamDetailPage | — | — |
| `ui/src/utils/theme.ts` | helper | 33 | ignore storage errors | — | — | localStorage |
| `ui/src/utils/time.ts` | helper | 156 | Relative time formatting utilities | AgentDetailPage, AgentMessagingPage, AgentTemplatesPage, AgentsPage (+15) | — | — |
| `ui/src/utils/transcript.ts` | helper | 26 | Lifecycle and usage events carry nothing to read. | JobDetailPage | — | — |
| `ui/src/components/ActionIconButtons.tsx` | layout | 98 | Copyright Contributors to the kubeadp project | AgentDetailPage, AgentTemplateDetailPage, CronJobDetailPage, JobDetailPage (+4) | — | — |
| `ui/src/components/AgentStatusBadge.tsx` | layout | 43 | AgentStatusBadge | AgentDetailPage, AgentTemplateDetailPage, AgentsPage, DashboardPage (+2) | — | — |
| `ui/src/components/AgentTemplateCard.tsx` | layout | 60 | Exports: AgentTemplateCard | AgentDetailPage | — | — |
| `ui/src/components/AuthGate.tsx` | layout | 91 | Exports: AuthGate, useAuthMode | — | fetch:/api/v1/info | useState(4), context, useRef(0) |
| `ui/src/components/Breadcrumbs.tsx` | layout | 48 | Exports: BreadcrumbItem | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentMessagingPage (+21) | — | — |
| `ui/src/components/CopyButton.tsx` | layout | 59 | CopyButton | AgentDetailPage, AgentEditPage, AgentMessagingPage, AgentTemplateDetailPage (+16) | — | useState(1) |
| `ui/src/components/CreateButton.tsx` | layout | 64 | Copyright Contributors to the kubeadp project | AgentDetailPage, AgentMessagingPage, AgentTemplateDetailPage, AgentTemplatesPage (+10) | — | — |
| `ui/src/components/CreateMenu.tsx` | layout | 45 | Exports: CREATE_MENU_ITEMS, CreateMenu, CreateMenuItem | — | — | — |
| `ui/src/components/DisplayName.tsx` | layout | 31 | Exports: DisplayName, DisplayNameProps, displayNameText | AgentDetailPage, AgentMessagingPage, CronJobDetailPage, DashboardPage (+4) | — | — |
| `ui/src/components/DropdownMenu.tsx` | layout | 153 | Copyright Contributors to the kubeadp project | AgentDetailPage, AgentMessagingPage, AgentTemplateDetailPage, AgentTemplatesPage (+10) | — | useState(2), useRef(0) |
| `ui/src/components/EditIconButton.tsx` | layout | 63 | Copyright Contributors to the kubeadp project | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentMessagingPage (+27) | — | — |
| `ui/src/components/EmptyState.tsx` | layout | 99 | Exports: AgentIcon, CronIcon, JobIcon | AgentDetailPage, AgentMessagingPage, AgentTemplatesPage, AgentsPage (+8) | — | — |
| `ui/src/components/EngineLabel.tsx` | layout | 58 | Exports: EngineLabel, EngineLabelProps, EngineLogo | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentTemplateCreatePage (+10) | — | — |
| `ui/src/components/ErrorState.tsx` | layout | 119 | Replaces the title that is derived from the error. | AgentDetailPage, AgentEditPage, AgentMessagingPage, AgentTemplateDetailPage (+16) | — | — |
| `ui/src/components/FeatureGate.tsx` | layout | 37 | Exports: FeatureGate, FeatureMap, FeatureProvider | — | — | context |
| `ui/src/components/FormShell.tsx` | layout | 760 | Exports: AdvancedPart, AdvancedPartConfig, FormSectionConfig | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentMessagingPage (+15) | — | useState(6), localStorage, useRef(0) |
| `ui/src/components/JobActionBar.tsx` | layout | 373 | Exports: JobActionBar, newFiles | JobDetailPage | cleanJob, commitJob, compactJob (+13) | useState(6) |
| `ui/src/components/Labels.tsx` | layout | 32 | Labels | AgentDetailPage, AgentTemplateDetailPage, ConfigPage, CronJobDetailPage (+2) | — | — |
| `ui/src/components/Layout.tsx` | layout | 626 | Exports: NAV_SECTIONS | — | getInfo, getNamespaces, getSystemLogSources (+2) | useState(5), localStorage, context |
| `ui/src/components/OriginChip.tsx` | layout | 117 | Exports: OriginChip | JobDetailPage | — | useState(1) |
| `ui/src/components/PageErrorBoundary.tsx` | layout | 38 | Keeps a page that fails to render from taking the whole console down: the | — | — | — |
| `ui/src/components/ProviderDownBanner.tsx` | layout | 57 | ProviderDownBanner | — | — | useState(1) |
| `ui/src/components/QuotaCreateWarning.tsx` | layout | 60 | Exports: QuotaCreateOutcome, QuotaCreateWarning, quotaCreateOutcome | CronJobCreatePage, CronJobEditPage, JobCreatePage | — | — |
| `ui/src/components/RawButton.tsx` | layout | 185 | Exports: RawButtonProps | AgentDetailPage, AgentMessagingPage, AgentTemplateDetailPage, ConfigPage (+5) | — | useState(2) |
| `ui/src/components/Skeleton.tsx` | layout | 79 | Exports: DashboardSkeleton, DetailSkeleton, TableSkeleton | AgentDetailPage, AgentMessagingPage, AgentTemplateDetailPage, AgentTemplateEditPage (+21) | — | — |
| `ui/src/components/StatusBadge.tsx` | layout | 36 | StatusBadge | AgentDetailPage, CronJobDetailPage, CronJobsPage, DashboardPage (+7) | — | — |
| `ui/src/components/TimeAgo.tsx` | layout | 25 | Re-render periodically to keep the relative time fresh | AgentDetailPage, AgentMessagingPage, AgentTemplatesPage, AgentsPage (+11) | — | useState(1) |
| `ui/src/components/ToastContainer.tsx` | layout | 42 | ToastContainer | — | — | — |
| `ui/src/components/messaging/MessagingCard.tsx` | layout | 71 | Copyright Contributors to the kubeadp project | AgentDetailPage, TeamDetailPage | listPolicies | — |
| `ui/src/pages/LoginPage.tsx` | layout | 178 | Exports: LoginPage | LoginPage | — | useState(5) |
| `ui/src/pages/NotFoundPage.tsx` | layout | 26 | NotFoundPage | NotFoundPage | — | — |
| `ui/src/pages/SessionsRedirectPage.tsx` | layout | 52 | Exports: SessionsRedirectPage | SessionsRedirectPage | getAgentSession | urlParams |
| `ui/src/components/ContextList.tsx` | list editor | 521 | Exports: ContextList, ContextListProps, gitWebUrl | ProjectDetailPage | — | useState(3), useRef(0) |
| `ui/src/components/ContextsEditor.tsx` | list editor | 189 | Exports: ContextsEditor, cleanContextItem, validateContextDraft | AgentDetailPage, CronJobCreatePage, CronJobEditPage, JobCreatePage (+5) | — | — |
| `ui/src/components/CredentialsEditor.tsx` | list editor | 168 | Exports: CredentialRow, CredentialsEditor, credentialRows | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentTemplateCreatePage (+10) | — | — |
| `ui/src/components/ExternalSecretsEditor.tsx` | list editor | 110 | Exports: ExternalSecretsEditor | ProjectCreatePage, ProjectEditPage | — | — |
| `ui/src/components/ItemEditorTable.tsx` | list editor | 270 | Exports: ItemEditorColumn, ItemEditorTable, ItemEditorTableProps | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentTemplateCreatePage (+13) | — | useState(5) |
| `ui/src/components/ListEditor.tsx` | list editor | 281 | Exports: DEFAULT_KEYED_KINDS, KeyedKindOption, KeyedListEditorProps | AgentCreatePage, AgentDetailPage, AgentEditPage, AgentTemplateCreatePage (+13) | — | useState(3) |
| `ui/src/components/MCPServersEditor.tsx` | list editor | 73 | Exports: MCPServersEditor | AgentDetailPage, CronJobCreatePage, CronJobEditPage, JobCreatePage (+5) | — | — |
| `ui/src/components/PluginsEditor.tsx` | list editor | 90 | Exports: PluginRow, PluginsEditor, pluginRows | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+3) | — | — |
| `ui/src/components/RepositoriesEditor.tsx` | list editor | 78 | Exports: RepositoriesEditor, cleanRepository | ProjectCreatePage, ProjectEditPage | — | — |
| `ui/src/components/RulesEditor.tsx` | list editor | 389 | Copyright Contributors to the kubeadp project | AgentDetailPage, CronJobCreatePage, CronJobEditPage, JobCreatePage (+8) | — | useState(3) |
| `ui/src/components/SandboxGrantsEditor.tsx` | list editor | 54 | Exports: SandboxGrantsEditor | AgentDetailPage, CronJobCreatePage, CronJobEditPage, JobCreatePage (+5) | — | — |
| `ui/src/components/SkillsEditor.tsx` | list editor | 66 | Exports: SkillsEditor, cleanSkill | AgentDetailPage, CronJobCreatePage, CronJobEditPage, JobCreatePage (+5) | — | — |
| `ui/src/components/pod/EnvVarsSection.tsx` | list editor | 387 | Exports: EnvVarsSection, EnvVarsSectionProps | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+1) | — | — |
| `ui/src/components/pod/LabelsAnnotationsSection.tsx` | list editor | 46 | Exports: LabelsAnnotationsSection, LabelsAnnotationsSectionProps | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+1) | — | — |
| `ui/src/components/pod/VolumesSection.tsx` | list editor | 770 | Exports: VolumeMountsEditor, VolumeMountsEditorProps, VolumesSection | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+1) | — | — |
| `ui/src/pages/AgentTemplatesPage.tsx` | list page | 211 | List page for AgentTemplates resources. | AgentTemplatesPage | deleteAgentTemplate, listAgentTemplates, listAllAgentTemplates | useState(2), urlParams, context |
| `ui/src/pages/AgentsPage.tsx` | list page | 327 | List page for Agents resources. | AgentsPage | deleteAgent, listAgentTemplates, listAgents (+2) | useState(2), urlParams, context |
| `ui/src/pages/CronJobsPage.tsx` | list page | 322 | List page for CronJobs resources. | CronJobsPage | deleteCronJob, listAllCronJobs, listCronJobs | useState(3), urlParams, context |
| `ui/src/pages/JobsPage.tsx` | list page | 501 | List page for Jobs resources. | JobsPage | deleteJob, listAgents, listAllAgents (+5) | useState(6), urlParams, context |
| `ui/src/pages/ProjectsPage.tsx` | list page | 268 | List page for Projects resources. | ProjectsPage | deleteProject, getNamespaces, listProjects | useState(1), urlParams, context |
| `ui/src/pages/RolesPage.tsx` | list page | 368 | Copyright Contributors to the kubeadp project | RolesPage | deleteClusterRole, deleteRole, getNamespaces (+2) | useState(2), urlParams, context |
| `ui/src/pages/SessionsPage.tsx` | list page | 250 | Copyright Contributors to the kubeadp project | SessionsPage | deleteAgentSession, listAgentSessions, listAllAgentSessions (+3) | useState(1), urlParams, context |
| `ui/src/pages/TeamsPage.tsx` | list page | 287 | List page for Teams resources. | TeamsPage | deleteTeam, getNamespaces, listTeams | useState(1), urlParams, context |
| `ui/src/components/AccessTab.tsx` | viewer | 617 | Exports: AccessOwnerKind, AccessTab, AccessTabProps | AgentDetailPage, JobDetailPage, TeamDetailPage | getAccessDiscovery, getAccessRoles, updateJobAccess (+1) | useState(5) |
| `ui/src/components/AgentJobsTable.tsx` | viewer | 143 | Exports: AgentJobRow, AgentJobsTable, AgentJobsTableProps | AgentDetailPage, TeamDetailPage | — | — |
| `ui/src/components/AgentPodLogsViewer.tsx` | viewer | 57 | Exports: AgentPodLogsViewer | AgentDetailPage | listAgentSessions, listJobs | — |
| `ui/src/components/AgentWorkerTabs.tsx` | viewer | 765 | Exports: AgentWorkerTabs | AgentDetailPage | cancelAgentWorkerAuth, deleteAgentWorkerAuthCredentials, getAgentWorkerAuthMethods (+11) | useState(10) |
| `ui/src/components/ConfigOverview.tsx` | viewer | 100 | Exports: ConfigOverview, settingLabel, settingsOf | ConfigPage | — | — |
| `ui/src/components/EffectiveSettingsPanel.tsx` | viewer | 72 | Exports: EffectiveSettingsPanel | JobDetailPage | — | — |
| `ui/src/components/JobDiffViewer.tsx` | viewer | 59 | Exports: JobDiffViewer | JobDetailPage | getJobDiff | useState(1) |
| `ui/src/components/JobFilesViewer.tsx` | viewer | 115 | Exports: JobFilesViewer | JobDetailPage | getJobCat, getJobFiles | useState(2) |
| `ui/src/components/JobReport.tsx` | viewer | 49 | Exports: JobReport | JobDetailPage | getJobReport | — |
| `ui/src/components/JobTodoViewer.tsx` | viewer | 48 | Exports: JobTodoViewer | JobDetailPage | getJobTodo | — |
| `ui/src/components/JobTranscriptViewer.tsx` | viewer | 170 | Exports: JobTranscriptViewer, RAW_PORTION_BYTES | JobDetailPage | getJobLog, getJobTranscript | useState(5), useRef(0) |
| `ui/src/components/JobWorkerPanel.tsx` | viewer | 153 | JobWorkerPanel shows the worker job the Job CR is bound to (status.worker). | JobDetailPage | — | — |
| `ui/src/components/LogScreen.tsx` | viewer | 520 | ANSI SGR fragments for the line columns. | AgentDetailPage, LogsPage | — | useState(4), useRef(0) |
| `ui/src/components/LogScreenView.tsx` | viewer | 171 | Exports: LogScreenView, LogScreenViewProps | AgentDetailPage, LogsPage | — | useState(1), urlParams |
| `ui/src/components/LogViewer.tsx` | viewer | 359 | LogViewer | JobDetailPage | getJobLogsUrl | useState(11), EventSource, useRef(0) |
| `ui/src/components/Markdown.tsx` | viewer | 33 | Exports: Markdown | JobDetailPage, ProjectDetailPage | — | — |
| `ui/src/components/QuotaPanel.tsx` | viewer | 646 | Exports: AgentQuotaPanel, AgentQuotaPanelProps, EnforcementBadge | AgentDetailPage | getAgentQuota, refreshAgentQuota | useState(2), useRef(0) |
| `ui/src/components/RawYamlPanel.tsx` | viewer | 86 | Exports: RawYamlPanelProps | AgentDetailPage, AgentMessagingPage, AgentTemplateDetailPage, ConfigPage (+5) | — | — |
| `ui/src/components/ResourceTable.tsx` | viewer | 578 | Exports: DeleteActionIcon, EditActionIcon, ResourceColumn | AgentMessagingPage, AgentTemplatesPage, AgentsPage, CronJobsPage (+6) | — | useState(2), urlParams |
| `ui/src/components/SessionDrawer.tsx` | viewer | 615 | Exports: SessionDrawer | AgentDetailPage, TeamDetailPage | deleteAgentSession, getAgentSessionLog, listAgentSessions (+4) | useState(6) |
| `ui/src/components/SessionPanel.tsx` | viewer | 150 | Format token count to human-readable string | AgentDetailPage, DashboardPage, JobDetailPage, JobsPage (+1) | — | — |
| `ui/src/components/SessionTerminal.tsx` | viewer | 470 | Exports: SessionState, SessionTerminalError, sessionTerminalUrl | AgentDetailPage, TeamDetailPage | — | useState(7), WebSocket, useRef(0) |
| `ui/src/components/TerminalPanel.tsx` | viewer | 249 | TerminalPanel | AgentDetailPage | — | useState(2), WebSocket, useRef(0) |
| `ui/src/components/TranscriptEntries.tsx` | viewer | 86 | Exports: TranscriptEntries | JobDetailPage | — | — |
| `ui/src/components/messaging/RuleDetail.tsx` | viewer | 95 | Copyright Contributors to the kubeadp project | AgentMessagingPage | — | — |
| `ui/src/components/messaging/TestAccessPanel.tsx` | viewer | 240 | Copyright Contributors to the kubeadp project | AgentMessagingPage | canMessage | useState(4) |
| `ui/src/components/pod/invalidYaml.ts` | viewer | 14 | Exports: InvalidYaml, InvalidYamlContext, invalidYamlError | AgentCreatePage, AgentEditPage, AgentTemplateCreatePage, AgentTemplateEditPage (+1) | — | — |

Docs in `ui/src/forms/`: `ui/src/forms/COVERAGE.md`, `ui/src/forms/README.md`.

## 2. Synthesis by Kind

### 2.1 `list page` (8 files, 2,534 lines)

**Common:** All 8 list pages (`AgentsPage`, `AgentTemplatesPage`, `CronJobsPage`, `JobsPage`, `ProjectsPage`, `RolesPage`, `SessionsPage`, `TeamsPage`; 211–501 lines each) share the same skeleton: read namespace from `NamespaceContext`, persist filters/sort/order in URL search params via `useFilterState`, fetch list via `useListAll` + `api.list*`, render `ResourceTable` + `ResourceFilter` + `ConfirmDialog` for deletes, and link names to detail pages.

**What differs per file:**
- `ui/src/pages/JobsPage.tsx` (501 lines) — REST: deleteJob, listAgents, listAllAgents, listAllCronJobs, listAllJobs (+3); state: useState(6), urlParams, context
- `ui/src/pages/RolesPage.tsx` (368 lines) — REST: deleteClusterRole, deleteRole, getNamespaces, listClusterRoles, listRoles; state: useState(2), urlParams, context
- `ui/src/pages/AgentsPage.tsx` (327 lines) — REST: deleteAgent, listAgentTemplates, listAgents, listAllAgentTemplates, listAllAgents; state: useState(2), urlParams, context
- `ui/src/pages/CronJobsPage.tsx` (322 lines) — REST: deleteCronJob, listAllCronJobs, listCronJobs; state: useState(3), urlParams, context
- `ui/src/pages/TeamsPage.tsx` (287 lines) — REST: deleteTeam, getNamespaces, listTeams; state: useState(1), urlParams, context
- `ui/src/pages/ProjectsPage.tsx` (268 lines) — REST: deleteProject, getNamespaces, listProjects; state: useState(1), urlParams, context
- `ui/src/pages/SessionsPage.tsx` (250 lines) — REST: deleteAgentSession, listAgentSessions, listAllAgentSessions, restartAgentSession, startAgentSession (+1); state: useState(1), urlParams, context
- `ui/src/pages/AgentTemplatesPage.tsx` (211 lines) — REST: deleteAgentTemplate, listAgentTemplates, listAllAgentTemplates; state: useState(2), urlParams, context

### 2.2 `detail page` (12 files, 6,076 lines)

**Common:** All 12 detail pages (142–1,208 lines) read `:namespace/:name` (or singleton/cluster params) from React Router, load the primary object plus related objects via `api.get*`, render status badges/conditions/tabs/YAML view/delete confirmation, and handle refresh/polling.

**What differs per file:**
- `ui/src/pages/AgentDetailPage.tsx` (1208 lines) — REST: deleteAgent, getAgent, getAgentYaml, listProjects, listTeams (+4); state: useState(10), urlParams, useRef(0)
- `ui/src/pages/AgentMessagingPage.tsx` (887 lines) — REST: createPolicy, deletePolicy, getAudit, getDirectory, getNamespaces (+2); state: useState(3), urlParams, context
- `ui/src/pages/JobDetailPage.tsx` (675 lines) — REST: deleteJob, getJob, getJobYaml, getQuotaOverrideRight, overrideJobQuota (+2); state: useState(5)
- `ui/src/pages/ProjectDetailPage.tsx` (573 lines) — REST: deleteProject, getProject, getProjectContextContent, listAgents, patchAgent; state: useState(3)
- `ui/src/pages/CronJobDetailPage.tsx` (555 lines) — REST: deleteCronJob, deleteJob, getCronJob, getCronJobHistory, getCronJobYaml (+3); state: useState(3)
- `ui/src/pages/DashboardPage.tsx` (504 lines) — REST: getNamespaces, listAgents, listAllAgents, listAllJobs, listJobs (+1); state: context
- `ui/src/pages/TeamDetailPage.tsx` (418 lines) — REST: deleteTeam, getTeam, listJobs; state: useState(1)
- `ui/src/pages/AgentTemplateDetailPage.tsx` (391 lines) — REST: deleteAgentTemplate, getAgentTemplate, getAgentTemplateYaml, listAgents; state: useState(2)
- `ui/src/pages/ShareTerminalPage.tsx` (309 lines) — REST: fetch:/s/${token}/info; state: useState(4), WebSocket, useRef(0)
- `ui/src/pages/RoleDetailPage.tsx` (235 lines) — REST: deleteClusterRole, deleteRole, getClusterRole, getRole; state: useState(1), context
- `ui/src/pages/ConfigPage.tsx` (179 lines) — REST: getConfig, getConfigYaml; state: useState(1)
- `ui/src/pages/LogsPage.tsx` (142 lines) — REST: getSystemLogSources, listAgentSessions, listAgents, listJobs; state: context

### 2.3 `form` (27 files, 4,712 lines)

**Common:** 12 resource/nested form components (127–577 lines) built on `FormShell` + `CollapsibleSection` + validation/submit state, plus 15 ultra-thin `*CreatePage`/`*EditPage` wrappers (15–95 lines) that parse route/query params, optionally fetch an existing object for edit mode, and pass props to the corresponding `*Form`.

**What differs per file:**
- `ui/src/components/SessionForm.tsx` (577 lines) — REST: createAgentSession, getAgent, patchAgentSession; state: useState(5), context
- `ui/src/components/JobOptionsForm.tsx` (540 lines) — REST: listProjectRepoBranches, listProjects; state: useState(2)
- `ui/src/components/messaging/RuleForm.tsx` (494 lines) — state: useState(12)
- `ui/src/components/AgentForm.tsx` (477 lines) — REST: createAgent, getAgentTemplate, listAgentTemplates, listProjects, listTeams (+1); state: useState(5), context
- `ui/src/components/ConfigForm.tsx` (442 lines) — REST: patchConfig; state: useState(8)
- `ui/src/components/RoleForm.tsx` (347 lines) — REST: createClusterRole, createRole, getAccessDiscovery, updateClusterRole, updateRole; state: useState(7), context
- `ui/src/components/AgentTemplateForm.tsx` (327 lines) — REST: createAgentTemplate, listTeams, patchAgentTemplate; state: useState(6), context
- `ui/src/components/CronJobForm.tsx` (315 lines) — REST: createCronJob, patchCronJob; state: useState(11), context
- `ui/src/components/JobSpecForm.tsx` (219 lines) — pure/presentational
- `ui/src/components/ProjectForm.tsx` (207 lines) — REST: createProject, patchProject; state: useState(7), context
- `ui/src/components/TeamForm.tsx` (131 lines) — REST: createTeam, updateTeam; state: useState(5), context
- `ui/src/components/JobForm.tsx` (127 lines) — REST: createJob, getJob; state: useState(3), urlParams, context
- `ui/src/pages/RoleEditPage.tsx` (95 lines) — REST: getClusterRole, getRole; state: useState(1), context
- `ui/src/pages/AgentEditPage.tsx` (53 lines) — REST: getAgent
- `ui/src/pages/SessionEditPage.tsx` (44 lines) — REST: getAgentSession
- `ui/src/pages/TeamEditPage.tsx` (44 lines) — REST: getTeam
- `ui/src/pages/AgentTemplateEditPage.tsx` (43 lines) — REST: getAgentTemplate
- `ui/src/pages/CronJobEditPage.tsx` (43 lines) — REST: getCronJob
- `ui/src/pages/ProjectEditPage.tsx` (43 lines) — REST: getProject
- `ui/src/pages/AgentCreatePage.tsx` (22 lines) — state: urlParams
- `ui/src/pages/SessionCreatePage.tsx` (21 lines) — pure/presentational
- `ui/src/pages/RoleCreatePage.tsx` (19 lines) — state: urlParams
- `ui/src/pages/TeamCreatePage.tsx` (19 lines) — state: urlParams
- `ui/src/pages/AgentTemplateCreatePage.tsx` (16 lines) — pure/presentational
- `ui/src/pages/CronJobCreatePage.tsx` (16 lines) — pure/presentational
- `ui/src/pages/ProjectCreatePage.tsx` (16 lines) — pure/presentational
- `ui/src/pages/JobCreatePage.tsx` (15 lines) — pure/presentational

### 2.4 `field editor` (45 files, 6,778 lines)

**Common:** Controlled input/selector/section components (mostly stateless or 1–2 `useState` for dropdown open/search) wrapping design-system primitives (`Select`, `MultiSelect`, `Checkbox`, `FormField`, `CollapsibleSection`) and emitting normalized values to parent forms.

**What differs per file:**
- `ui/src/components/AgentSettings.tsx` (651 lines) — REST: example; state: useState(1)
- `ui/src/components/pod/SecuritySection.tsx` (390 lines) — pure/presentational
- `ui/src/components/Select.tsx` (324 lines) — state: useState(3), useRef(0)
- `ui/src/components/LogFilterBar.tsx` (306 lines) — state: useState(4)
- `ui/src/forms/specFields.tsx` (295 lines) — pure/presentational
- `ui/src/components/MultiSelect.tsx` (249 lines) — state: useState(2), useRef(0)
- `ui/src/components/pod/PodSpecEditor.tsx` (249 lines) — pure/presentational
- `ui/src/components/pod/SchedulingSection.tsx` (242 lines) — pure/presentational
- `ui/src/components/messaging/chips.tsx` (217 lines) — pure/presentational
- `ui/src/components/pod/StructuredField.tsx` (214 lines) — REST: getSchema; state: useState(3), context, useRef(0)
- `ui/src/components/ReferencePicker.tsx` (209 lines) — REST: listAgentTemplates, listAgents, listAllAgentTemplates, listAllAgents, listProjects (+2); state: useState(1)
- `ui/src/components/RunInputs.tsx` (205 lines) — pure/presentational
- `ui/src/components/CollapsibleSection.tsx` (200 lines) — state: useState(2), localStorage
- `ui/src/components/AccessEditor.tsx` (191 lines) — pure/presentational
- `ui/src/components/NamespaceSelector.tsx` (171 lines) — state: useState(2), useRef(0); no page caller (dead or registry/entry)
- `ui/src/components/AccessFormSection.tsx` (160 lines) — REST: getAccessDiscovery, getAccessRoles; state: useState(1)
- `ui/src/components/pod/KeyValueRows.tsx` (153 lines) — state: useState(1)
- `ui/src/components/pod/ResourcesSection.tsx` (153 lines) — pure/presentational
- `ui/src/components/StorageSection.tsx` (150 lines) — REST: listStorageClasses
- `ui/src/components/ConditionsSection.tsx` (140 lines) — state: useState(2)
- `ui/src/components/ResourceFilter.tsx` (139 lines) — state: urlParams
- `ui/src/components/pod/SystemContainersSection.tsx` (118 lines) — pure/presentational
- `ui/src/components/RoleRuleRows.tsx` (112 lines) — pure/presentational
- `ui/src/components/DurationInput.tsx` (110 lines) — state: useState(1)
- `ui/src/components/pod/QuantityInput.tsx` (109 lines) — pure/presentational
- `ui/src/components/Checkbox.tsx` (108 lines) — state: useRef(0)
- `ui/src/components/ProjectPicker.tsx` (105 lines) — REST: listProjects
- `ui/src/components/NameField.tsx` (104 lines) — REST: previewObjectName; state: useState(1)
- `ui/src/components/CronScheduleEditor.tsx` (103 lines) — pure/presentational
- `ui/src/components/SecretOrValueField.tsx` (98 lines) — state: useState(1)
- `ui/src/components/IdentityFields.tsx` (84 lines) — pure/presentational
- `ui/src/components/AgentPicker.tsx` (80 lines) — REST: listAllAgents
- `ui/src/components/FormSection.tsx` (79 lines) — no page caller (dead or registry/entry)
- `ui/src/components/ModelPicker.tsx` (79 lines) — REST: getAgentWorkerModels; state: useState(1)
- `ui/src/components/pod/LifecycleSection.tsx` (65 lines) — pure/presentational
- `ui/src/components/HindsightMemoryRows.tsx` (61 lines) — pure/presentational
- `ui/src/components/InstructionsEditor.tsx` (60 lines) — pure/presentational
- `ui/src/components/TriSelect.tsx` (60 lines) — pure/presentational
- `ui/src/components/EngineTermsFields.tsx` (57 lines) — pure/presentational
- `ui/src/forms/fieldRegistry.ts` (56 lines) — no page caller (dead or registry/entry)
- `ui/src/components/GitSourceFields.tsx` (39 lines) — pure/presentational
- `ui/src/components/NamespaceField.tsx` (34 lines) — REST: getNamespaces; state: context
- `ui/src/components/FormField.tsx` (29 lines) — pure/presentational
- `ui/src/components/EffortSelect.tsx` (18 lines) — pure/presentational
- `ui/src/components/SearchableSelect.tsx` (2 lines) — no page caller (dead or registry/entry)

### 2.5 `list editor` (15 files, 3,492 lines)

**Common:** Array/table editors built around `ItemEditorTable` (add/edit/remove row panel, inline validation, optional `AdvancedPart`), keeping only the active draft row index in local state.

**What differs per file:**
- `ui/src/components/pod/VolumesSection.tsx` (770 lines) — pure/presentational
- `ui/src/components/ContextList.tsx` (521 lines) — state: useState(3), useRef(0)
- `ui/src/components/RulesEditor.tsx` (389 lines) — state: useState(3)
- `ui/src/components/pod/EnvVarsSection.tsx` (387 lines) — pure/presentational
- `ui/src/components/ListEditor.tsx` (281 lines) — state: useState(3)
- `ui/src/components/ItemEditorTable.tsx` (270 lines) — state: useState(5)
- `ui/src/components/ContextsEditor.tsx` (189 lines) — pure/presentational
- `ui/src/components/CredentialsEditor.tsx` (168 lines) — pure/presentational
- `ui/src/components/ExternalSecretsEditor.tsx` (110 lines) — pure/presentational
- `ui/src/components/PluginsEditor.tsx` (90 lines) — pure/presentational
- `ui/src/components/RepositoriesEditor.tsx` (78 lines) — pure/presentational
- `ui/src/components/MCPServersEditor.tsx` (73 lines) — pure/presentational
- `ui/src/components/SkillsEditor.tsx` (66 lines) — pure/presentational
- `ui/src/components/SandboxGrantsEditor.tsx` (54 lines) — pure/presentational
- `ui/src/components/pod/LabelsAnnotationsSection.tsx` (46 lines) — pure/presentational

### 2.6 `dialog` (4 files, 798 lines)

**Common:** Modal dialogs with title/description/body/primary action/cancel button, inline request error display, and focus/escape handling.

**What differs per file:**
- `ui/src/components/SearchDialog.tsx` (301 lines) — REST: getNamespaces, listAllAgentSessions, listAllAgentTemplates, listAllAgents, listAllCronJobs (+3); state: useState(3), useRef(0); no page caller (dead or registry/entry)
- `ui/src/components/SessionShareDialog.tsx` (227 lines) — REST: deleteSessionShare, getSessionShare, updateSessionShare; state: useState(8)
- `ui/src/components/ConfirmDialog.tsx` (158 lines) — state: useRef(0)
- `ui/src/components/Dialog.tsx` (112 lines) — state: useRef(0)

### 2.7 `viewer` (27 files, 6,660 lines)

**Common:** Read-only or interactive inspection panels/tabs/drawers (logs, diffs, files, YAML, terminal, events, quota, access, audit) that fetch subresource data from `api.*` and display it with filters/refresh.

**What differs per file:**
- `ui/src/components/AgentWorkerTabs.tsx` (765 lines) — REST: cancelAgentWorkerAuth, deleteAgentWorkerAuthCredentials, getAgentWorkerAuthMethods, getAgentWorkerAuthStatus, getAgentWorkerJobs (+9); state: useState(10)
- `ui/src/components/QuotaPanel.tsx` (646 lines) — REST: getAgentQuota, refreshAgentQuota; state: useState(2), useRef(0)
- `ui/src/components/AccessTab.tsx` (617 lines) — REST: getAccessDiscovery, getAccessRoles, updateJobAccess, updateSessionAccess; state: useState(5)
- `ui/src/components/SessionDrawer.tsx` (615 lines) — REST: deleteAgentSession, getAgentSessionLog, listAgentSessions, messageAgentSession, restartAgentSession (+2); state: useState(6)
- `ui/src/components/ResourceTable.tsx` (578 lines) — state: useState(2), urlParams
- `ui/src/components/LogScreen.tsx` (520 lines) — state: useState(4), useRef(0)
- `ui/src/components/SessionTerminal.tsx` (470 lines) — state: useState(7), WebSocket, useRef(0)
- `ui/src/components/LogViewer.tsx` (359 lines) — REST: getJobLogsUrl; state: useState(11), EventSource, useRef(0)
- `ui/src/components/TerminalPanel.tsx` (249 lines) — state: useState(2), WebSocket, useRef(0)
- `ui/src/components/messaging/TestAccessPanel.tsx` (240 lines) — REST: canMessage; state: useState(4)
- `ui/src/components/LogScreenView.tsx` (171 lines) — state: useState(1), urlParams
- `ui/src/components/JobTranscriptViewer.tsx` (170 lines) — REST: getJobLog, getJobTranscript; state: useState(5), useRef(0)
- `ui/src/components/JobWorkerPanel.tsx` (153 lines) — pure/presentational
- `ui/src/components/SessionPanel.tsx` (150 lines) — pure/presentational
- `ui/src/components/AgentJobsTable.tsx` (143 lines) — pure/presentational
- `ui/src/components/JobFilesViewer.tsx` (115 lines) — REST: getJobCat, getJobFiles; state: useState(2)
- `ui/src/components/ConfigOverview.tsx` (100 lines) — pure/presentational
- `ui/src/components/messaging/RuleDetail.tsx` (95 lines) — pure/presentational
- `ui/src/components/RawYamlPanel.tsx` (86 lines) — pure/presentational
- `ui/src/components/TranscriptEntries.tsx` (86 lines) — pure/presentational
- `ui/src/components/EffectiveSettingsPanel.tsx` (72 lines) — pure/presentational
- `ui/src/components/JobDiffViewer.tsx` (59 lines) — REST: getJobDiff; state: useState(1)
- `ui/src/components/AgentPodLogsViewer.tsx` (57 lines) — REST: listAgentSessions, listJobs
- `ui/src/components/JobReport.tsx` (49 lines) — REST: getJobReport
- `ui/src/components/JobTodoViewer.tsx` (48 lines) — REST: getJobTodo
- `ui/src/components/Markdown.tsx` (33 lines) — pure/presentational
- `ui/src/components/pod/invalidYaml.ts` (14 lines) — pure/presentational

### 2.8 `layout` (32 files, 3,825 lines)

**Common:** Chrome, navigation, badges, chips, empty/error states, buttons, menus, and structural shells shared across pages and forms. Usually stateless aside from sidebar collapse (`localStorage`) or open/close toggles.

**What differs per file:**
- `ui/src/components/FormShell.tsx` (760 lines) — state: useState(6), localStorage, useRef(0)
- `ui/src/components/Layout.tsx` (626 lines) — REST: getInfo, getNamespaces, getSystemLogSources, listAgents, listAllJobs; state: useState(5), localStorage, context; no page caller (dead or registry/entry)
- `ui/src/components/JobActionBar.tsx` (373 lines) — REST: cleanJob, commitJob, compactJob, discardJob, forkJob (+11); state: useState(6)
- `ui/src/components/RawButton.tsx` (185 lines) — state: useState(2)
- `ui/src/pages/LoginPage.tsx` (178 lines) — state: useState(5)
- `ui/src/components/DropdownMenu.tsx` (153 lines) — state: useState(2), useRef(0)
- `ui/src/components/ErrorState.tsx` (119 lines) — pure/presentational
- `ui/src/components/OriginChip.tsx` (117 lines) — state: useState(1)
- `ui/src/components/EmptyState.tsx` (99 lines) — pure/presentational
- `ui/src/components/ActionIconButtons.tsx` (98 lines) — pure/presentational
- `ui/src/components/AuthGate.tsx` (91 lines) — REST: fetch:/api/v1/info; state: useState(4), context, useRef(0); no page caller (dead or registry/entry)
- `ui/src/components/Skeleton.tsx` (79 lines) — pure/presentational
- `ui/src/components/messaging/MessagingCard.tsx` (71 lines) — REST: listPolicies
- `ui/src/components/CreateButton.tsx` (64 lines) — pure/presentational
- `ui/src/components/EditIconButton.tsx` (63 lines) — pure/presentational
- `ui/src/components/AgentTemplateCard.tsx` (60 lines) — pure/presentational
- `ui/src/components/QuotaCreateWarning.tsx` (60 lines) — pure/presentational
- `ui/src/components/CopyButton.tsx` (59 lines) — state: useState(1)
- `ui/src/components/EngineLabel.tsx` (58 lines) — pure/presentational
- `ui/src/components/ProviderDownBanner.tsx` (57 lines) — state: useState(1); no page caller (dead or registry/entry)
- `ui/src/pages/SessionsRedirectPage.tsx` (52 lines) — REST: getAgentSession; state: urlParams
- `ui/src/components/Breadcrumbs.tsx` (48 lines) — pure/presentational
- `ui/src/components/CreateMenu.tsx` (45 lines) — no page caller (dead or registry/entry)
- `ui/src/components/AgentStatusBadge.tsx` (43 lines) — pure/presentational
- `ui/src/components/ToastContainer.tsx` (42 lines) — no page caller (dead or registry/entry)
- `ui/src/components/PageErrorBoundary.tsx` (38 lines) — no page caller (dead or registry/entry)
- `ui/src/components/FeatureGate.tsx` (37 lines) — state: context; no page caller (dead or registry/entry)
- `ui/src/components/StatusBadge.tsx` (36 lines) — pure/presentational
- `ui/src/components/Labels.tsx` (32 lines) — pure/presentational
- `ui/src/components/DisplayName.tsx` (31 lines) — pure/presentational
- `ui/src/pages/NotFoundPage.tsx` (26 lines) — pure/presentational
- `ui/src/components/TimeAgo.tsx` (25 lines) — state: useState(1)

### 2.9 `helper` (46 files, 4,902 lines)

**Common:** Pure TypeScript utilities (`ui/src/utils/*`, `ui/src/lib/*`), custom hooks (`ui/src/hooks/*`), form-coverage schema registries (`ui/src/forms/registry/*`), and shared model/validation helpers (`pod/types.ts`, `pod/schemaValidator.ts`, `messaging/model.ts`).

**What differs per file:**
- `ui/src/components/messaging/model.ts` (419 lines) — pure/presentational
- `ui/src/components/pod/types.ts` (405 lines) — pure/presentational
- `ui/src/utils/logFilters.ts` (294 lines) — pure/presentational
- `ui/src/forms/coverage.ts` (274 lines) — no page caller (dead or registry/entry)
- `ui/src/utils/logStreams.ts` (236 lines) — REST: fetchAgentPodLogText, fetchSystemLogText, getAgentPodLogsUrl, getAgentPods, getSystemLogStreamUrl; state: EventSource
- `ui/src/forms/registry/cronjob.ts` (220 lines) — no page caller (dead or registry/entry)
- `ui/src/forms/registry/project.ts` (203 lines) — no page caller (dead or registry/entry)
- `ui/src/utils/parseLogLine.ts` (200 lines) — pure/presentational
- `ui/src/hooks/useFilterState.ts` (174 lines) — state: useState(1), urlParams
- `ui/src/components/pod/schemaValidator.ts` (161 lines) — pure/presentational
- `ui/src/hooks/useLogFeed.ts` (159 lines) — state: useState(2), useReducer, useRef(0)
- `ui/src/utils/time.ts` (156 lines) — pure/presentational
- `ui/src/forms/registry/agent.ts` (145 lines) — no page caller (dead or registry/entry)
- `ui/src/lib/conditions.ts` (144 lines) — pure/presentational
- `ui/src/forms/registry/agenttemplate.ts` (136 lines) — no page caller (dead or registry/entry)
- `ui/src/forms/registry/agentsession.ts` (128 lines) — no page caller (dead or registry/entry)
- `ui/src/utils/cron.ts` (113 lines) — pure/presentational
- `ui/src/forms/registry/job.ts` (107 lines) — no page caller (dead or registry/entry)
- `ui/src/utils/jobStatus.ts` (98 lines) — pure/presentational
- `ui/src/forms/registry/kubeadpconfig.ts` (93 lines) — no page caller (dead or registry/entry)
- `ui/src/utils/logState.ts` (89 lines) — pure/presentational
- `ui/src/hooks/useDropdownPosition.ts` (87 lines) — state: useState(1)
- `ui/src/forms/spec.ts` (70 lines) — pure/presentational
- `ui/src/utils/teamHealth.ts` (69 lines) — pure/presentational
- `ui/src/utils/templates.ts` (65 lines) — pure/presentational
- `ui/src/hooks/useListAll.ts` (62 lines) — state: useRef(0)
- `ui/src/lib/yaml.ts` (59 lines) — pure/presentational
- `ui/src/forms/registry/knownGaps.ts` (56 lines) — no page caller (dead or registry/entry)
- `ui/src/forms/registry/ignoredFields.ts` (54 lines) — no page caller (dead or registry/entry)
- `ui/src/utils/logTypes.ts` (50 lines) — pure/presentational
- `ui/src/utils/terminal.ts` (36 lines) — pure/presentational
- `ui/src/forms/registry/a2apolicy.ts` (33 lines) — no page caller (dead or registry/entry)
- `ui/src/utils/theme.ts` (33 lines) — state: localStorage; no page caller (dead or registry/entry)
- `ui/src/forms/registry/index.ts` (26 lines) — no page caller (dead or registry/entry)
- `ui/src/utils/cookies.ts` (26 lines) — pure/presentational
- `ui/src/utils/transcript.ts` (26 lines) — pure/presentational
- `ui/src/components/pod/index.ts` (24 lines) — pure/presentational
- `ui/src/components/pod/styles.ts` (24 lines) — pure/presentational
- `ui/src/lib/menuStyles.ts` (23 lines) — pure/presentational
- `ui/src/utils/roleRoutes.ts` (23 lines) — pure/presentational
- `ui/src/lib/formStyles.ts` (18 lines) — pure/presentational
- `ui/src/utils/clipboard.ts` (18 lines) — pure/presentational
- `ui/src/forms/registry/team.ts` (17 lines) — no page caller (dead or registry/entry)
- `ui/src/hooks/useDebounce.ts` (17 lines) — state: useState(1)
- `ui/src/utils/agent.ts` (16 lines) — no page caller (dead or registry/entry)
- `ui/src/utils/labels.ts` (16 lines) — pure/presentational

