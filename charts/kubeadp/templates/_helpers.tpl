{{/*
Expand the name of the chart.
*/}}
{{- define "kubeadp.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
*/}}
{{- define "kubeadp.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Create chart name and version as used by the chart label.
*/}}
{{- define "kubeadp.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Common labels
*/}}
{{- define "kubeadp.labels" -}}
helm.sh/chart: {{ include "kubeadp.chart" . }}
{{ include "kubeadp.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- with .Values.commonLabels }}
{{ toYaml . }}
{{- end }}
{{- end }}

{{/*
Selector labels
*/}}
{{- define "kubeadp.selectorLabels" -}}
app.kubernetes.io/name: {{ include "kubeadp.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Controller labels
*/}}
{{- define "kubeadp.controller.labels" -}}
{{ include "kubeadp.labels" . }}
app.kubernetes.io/component: controller
{{- end }}

{{/*
Controller selector labels
*/}}
{{- define "kubeadp.controller.selectorLabels" -}}
{{ include "kubeadp.selectorLabels" . }}
app.kubernetes.io/component: controller
{{- end }}

{{/*
Create the name of the controller service account to use
*/}}
{{- define "kubeadp.controller.serviceAccountName" -}}
{{- if .Values.controller.serviceAccount.name }}
{{- .Values.controller.serviceAccount.name }}
{{- else }}
{{- printf "%s-controller" (include "kubeadp.fullname" .) }}
{{- end }}
{{- end }}

{{/*
Controller image
*/}}
{{- define "kubeadp.controller.image" -}}
{{- $img := default dict (default dict .Values.controller).image }}
{{- $repo := default "ghcr.io/cjblackout/kubeadp" $img.repository }}
{{- $tag := default .Chart.AppVersion $img.tag }}
{{- printf "%s:%s" $repo $tag }}
{{- end }}

{{/*
Default kubeadp-agent image for Agent pods (digest wins over tag)
*/}}
{{- define "kubeadp.agent.image" -}}
{{- $img := default dict (default dict .Values.agent).image }}
{{- $repo := default "ghcr.io/cjblackout/kubeadp-agent" $img.repository }}
{{- $digest := default "" $img.digest }}
{{- $tag := default "" $img.tag }}
{{- if $digest }}
{{- printf "%s@%s" $repo $digest }}
{{- else if $tag }}
{{- printf "%s:%s" $repo $tag }}
{{- else }}
{{- printf "%s:%s" $repo .Chart.AppVersion }}
{{- end }}
{{- end }}

{{/*
Default executor image for Agent pods (digest wins over tag)
*/}}
{{- define "kubeadp.agent.executorImage" -}}
{{- $img := default dict (default dict .Values.agent).executorImage }}
{{- $repo := default "ghcr.io/cjblackout/kubeadp-devbox" $img.repository }}
{{- $digest := default "" $img.digest }}
{{- $tag := default "" $img.tag }}
{{- if $digest }}
{{- printf "%s@%s" $repo $digest }}
{{- else if $tag }}
{{- printf "%s:%s" $repo $tag }}
{{- else }}
{{- printf "%s:%s" $repo .Chart.AppVersion }}
{{- end }}
{{- end }}

{{/*
Namespace
*/}}
{{- define "kubeadp.namespace" -}}
{{- default .Release.Namespace .Values.namespaceOverride }}
{{- end }}

{{/*
Webhook labels
*/}}
{{- define "kubeadp.webhook.labels" -}}
{{ include "kubeadp.labels" . }}
app.kubernetes.io/component: webhook
{{- end }}

{{/*
Webhook selector labels
*/}}
{{- define "kubeadp.webhook.selectorLabels" -}}
{{ include "kubeadp.selectorLabels" . }}
app.kubernetes.io/component: webhook
{{- end }}

{{/*
Server labels
*/}}
{{- define "kubeadp.server.labels" -}}
{{ include "kubeadp.labels" . }}
app.kubernetes.io/component: server
{{- end }}

{{/*
Server selector labels
*/}}
{{- define "kubeadp.server.selectorLabels" -}}
{{ include "kubeadp.selectorLabels" . }}
app.kubernetes.io/component: server
{{- end }}

{{/*
Create the name of the server service account to use
*/}}
{{- define "kubeadp.server.serviceAccountName" -}}
{{- if .Values.server.serviceAccount.name }}
{{- .Values.server.serviceAccount.name }}
{{- else }}
{{- printf "%s-server" (include "kubeadp.fullname" .) }}
{{- end }}
{{- end }}

{{/*
Server image
*/}}
{{- define "kubeadp.server.image" -}}
{{- $img := default dict (default dict .Values.server).image }}
{{- $repo := default "ghcr.io/cjblackout/kubeadp" $img.repository }}
{{- $tag := default .Chart.AppVersion $img.tag }}
{{- printf "%s:%s" $repo $tag }}
{{- end }}

{{/*
Name of the server Service (server.service.name overrides the default).
*/}}
{{- define "kubeadp.server.serviceName" -}}
{{- default (printf "%s-server" (include "kubeadp.fullname" .)) .Values.server.service.name }}
{{- end }}
