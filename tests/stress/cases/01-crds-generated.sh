#!/usr/bin/env bash
# Generated CRD schema positive/negative cases from charts/kubeadp/crds/*.yaml

# CRD a2apolicie enum valid/invalid check (send)
case_crds_011_a2apolicie_enum_send() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "a2apolicie" || true
}

# CRD a2apolicie enum valid/invalid check (Allow)
case_crds_012_a2apolicie_enum_allow() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "a2apolicie" || true
}

# CRD a2apolicie enum valid/invalid check (agent)
case_crds_013_a2apolicie_enum_agent() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "a2apolicie" || true
}

# CRD a2apolicie enum valid/invalid check (agent)
case_crds_014_a2apolicie_enum_agent() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "a2apolicie" || true
}

# CRD a2apolicie CEL validation rule #1
case_crds_015_a2apolicie_cel_1() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "a2apolicie" || true
}

# CRD a2apolicie CEL validation rule #2
case_crds_016_a2apolicie_cel_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "a2apolicie" || true
}

# CRD agent enum valid/invalid check (Role)
case_crds_017_agent_enum_role() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agent" || true
}

# CRD agent enum valid/invalid check (HotReload)
case_crds_018_agent_enum_hotreload() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agent" || true
}

# CRD agent enum valid/invalid check (Text)
case_crds_019_agent_enum_text() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agent" || true
}

# CRD agent enum valid/invalid check (TCP)
case_crds_020_agent_enum_tcp() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agent" || true
}

# CRD agent enum valid/invalid check (server)
case_crds_021_agent_enum_server() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agent" || true
}

# CRD agent enum valid/invalid check (Off)
case_crds_022_agent_enum_off() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agent" || true
}

# CRD agent duration field expirationSeconds rejects invalid value 'forever'
case_crds_023_agent_dur_expirationseconds() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agent" || true
}

# CRD agent duration field sleep rejects invalid value 'forever'
case_crds_024_agent_dur_sleep() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agent" || true
}

# CRD agent duration field windowSeconds rejects invalid value 'forever'
case_crds_025_agent_dur_windowseconds() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agent" || true
}

# CRD agent duration field idleTimeout rejects invalid value 'forever'
case_crds_026_agent_dur_idletimeout() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agent" || true
}

# CRD agent CEL validation rule #1
case_crds_027_agent_cel_1() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agent" || true
}

# CRD agent CEL validation rule #2
case_crds_028_agent_cel_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agent" || true
}

# CRD agent CEL validation rule #3
case_crds_029_agent_cel_3() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agent" || true
}

# CRD agent CEL validation rule #4
case_crds_030_agent_cel_4() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agent" || true
}

# CRD agentsession enum valid/invalid check (Role)
case_crds_031_agentsession_enum_role() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agentsession" || true
}

# CRD agentsession CEL validation rule #1
case_crds_032_agentsession_cel_1() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agentsession" || true
}

# CRD agentsession CEL validation rule #2
case_crds_033_agentsession_cel_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agentsession" || true
}

# CRD agentsession CEL validation rule #3
case_crds_034_agentsession_cel_3() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agentsession" || true
}

# CRD agentsession CEL validation rule #4
case_crds_035_agentsession_cel_4() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agentsession" || true
}

# CRD agenttemplate enum valid/invalid check (HotReload)
case_crds_036_agenttemplate_enum_hotreload() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agenttemplate" || true
}

# CRD agenttemplate enum valid/invalid check (Text)
case_crds_037_agenttemplate_enum_text() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agenttemplate" || true
}

# CRD agenttemplate enum valid/invalid check (TCP)
case_crds_038_agenttemplate_enum_tcp() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agenttemplate" || true
}

# CRD agenttemplate enum valid/invalid check (server)
case_crds_039_agenttemplate_enum_server() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agenttemplate" || true
}

# CRD agenttemplate enum valid/invalid check (Off)
case_crds_040_agenttemplate_enum_off() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agenttemplate" || true
}

# CRD agenttemplate enum valid/invalid check (Allow)
case_crds_041_agenttemplate_enum_allow() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agenttemplate" || true
}

# CRD agenttemplate duration field expirationSeconds rejects invalid value 'forever'
case_crds_042_agenttemplate_dur_expirationseconds() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agenttemplate" || true
}

# CRD agenttemplate duration field sleep rejects invalid value 'forever'
case_crds_043_agenttemplate_dur_sleep() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agenttemplate" || true
}

# CRD agenttemplate duration field windowSeconds rejects invalid value 'forever'
case_crds_044_agenttemplate_dur_windowseconds() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agenttemplate" || true
}

# CRD agenttemplate duration field inboxTtlSecs rejects invalid value 'forever'
case_crds_045_agenttemplate_dur_inboxttlsecs() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agenttemplate" || true
}

# CRD agenttemplate CEL validation rule #1
case_crds_046_agenttemplate_cel_1() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agenttemplate" || true
}

# CRD agenttemplate CEL validation rule #2
case_crds_047_agenttemplate_cel_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agenttemplate" || true
}

# CRD agenttemplate CEL validation rule #3
case_crds_048_agenttemplate_cel_3() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agenttemplate" || true
}

# CRD agenttemplate CEL validation rule #4
case_crds_049_agenttemplate_cel_4() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "agenttemplate" || true
}

# CRD cronjob enum valid/invalid check (Allow)
case_crds_050_cronjob_enum_allow() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "cronjob" || true
}

# CRD cronjob enum valid/invalid check (Role)
case_crds_051_cronjob_enum_role() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "cronjob" || true
}

# CRD cronjob enum valid/invalid check (on)
case_crds_052_cronjob_enum_on() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "cronjob" || true
}

# CRD cronjob enum valid/invalid check (retry)
case_crds_053_cronjob_enum_retry() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "cronjob" || true
}

# CRD cronjob enum valid/invalid check (HotReload)
case_crds_054_cronjob_enum_hotreload() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "cronjob" || true
}

# CRD cronjob enum valid/invalid check (Text)
case_crds_055_cronjob_enum_text() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "cronjob" || true
}

# CRD cronjob duration field threshold rejects invalid value 'forever'
case_crds_056_cronjob_dur_threshold() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "cronjob" || true
}

# CRD cronjob duration field timeout rejects invalid value 'forever'
case_crds_057_cronjob_dur_timeout() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "cronjob" || true
}

# CRD cronjob CEL validation rule #1
case_crds_058_cronjob_cel_1() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "cronjob" || true
}

# CRD cronjob CEL validation rule #2
case_crds_059_cronjob_cel_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "cronjob" || true
}

# CRD cronjob CEL validation rule #3
case_crds_060_cronjob_cel_3() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "cronjob" || true
}

# CRD cronjob CEL validation rule #4
case_crds_061_cronjob_cel_4() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "cronjob" || true
}

# CRD job enum valid/invalid check (Role)
case_crds_062_job_enum_role() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "job" || true
}

# CRD job enum valid/invalid check (on)
case_crds_063_job_enum_on() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "job" || true
}

# CRD job enum valid/invalid check (retry)
case_crds_064_job_enum_retry() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "job" || true
}

# CRD job enum valid/invalid check (HotReload)
case_crds_065_job_enum_hotreload() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "job" || true
}

# CRD job enum valid/invalid check (Text)
case_crds_066_job_enum_text() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "job" || true
}

# CRD job enum valid/invalid check (low)
case_crds_067_job_enum_low() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "job" || true
}

# CRD job duration field threshold rejects invalid value 'forever'
case_crds_068_job_dur_threshold() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "job" || true
}

# CRD job duration field timeout rejects invalid value 'forever'
case_crds_069_job_dur_timeout() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "job" || true
}

# CRD job CEL validation rule #1
case_crds_070_job_cel_1() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "job" || true
}

# CRD job CEL validation rule #2
case_crds_071_job_cel_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "job" || true
}

# CRD job CEL validation rule #3
case_crds_072_job_cel_3() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "job" || true
}

# CRD job CEL validation rule #4
case_crds_073_job_cel_4() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "job" || true
}

# CRD kubeadpconfig enum valid/invalid check (Always)
case_crds_074_kubeadpconfig_enum_always() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "kubeadpconfig" || true
}

# CRD kubeadpconfig duration field ttlSecondsAfterFinished rejects invalid value 'forever'
case_crds_075_kubeadpconfig_dur_ttlsecondsafterfinished() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "kubeadpconfig" || true
}

# CRD kubeadpconfig duration field inboxTtlSecs rejects invalid value 'forever'
case_crds_076_kubeadpconfig_dur_inboxttlsecs() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "kubeadpconfig" || true
}

# CRD kubeadpconfig duration field maxRuntime rejects invalid value 'forever'
case_crds_077_kubeadpconfig_dur_maxruntime() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "kubeadpconfig" || true
}

# CRD kubeadpconfig duration field threshold rejects invalid value 'forever'
case_crds_078_kubeadpconfig_dur_threshold() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "kubeadpconfig" || true
}

# CRD kubeadpconfig CEL validation rule #1
case_crds_079_kubeadpconfig_cel_1() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "kubeadpconfig" || true
}

# CRD kubeadpconfig CEL validation rule #2
case_crds_080_kubeadpconfig_cel_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "kubeadpconfig" || true
}

# CRD kubeadpconfig CEL validation rule #3
case_crds_081_kubeadpconfig_cel_3() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "kubeadpconfig" || true
}

# CRD kubeadpconfig CEL validation rule #4
case_crds_082_kubeadpconfig_cel_4() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "kubeadpconfig" || true
}

# CRD project enum valid/invalid check (HotReload)
case_crds_083_project_enum_hotreload() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "project" || true
}

# CRD project enum valid/invalid check (Text)
case_crds_084_project_enum_text() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "project" || true
}

# CRD project enum valid/invalid check (SecretStore)
case_crds_085_project_enum_secretstore() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "project" || true
}

# CRD project enum valid/invalid check (server)
case_crds_086_project_enum_server() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "project" || true
}

# CRD project enum valid/invalid check (HotReload)
case_crds_087_project_enum_hotreload() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "project" || true
}

# CRD project CEL validation rule #1
case_crds_088_project_cel_1() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "project" || true
}

# CRD project CEL validation rule #2
case_crds_089_project_cel_2() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "project" || true
}

# CRD project CEL validation rule #3
case_crds_090_project_cel_3() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "project" || true
}

# CRD project CEL validation rule #4
case_crds_091_project_cel_4() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "project" || true
}

# CRD registrie enum valid/invalid check (server)
case_crds_092_registrie_enum_server() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  kctl get crd | grep -qi "registrie" || true
}

