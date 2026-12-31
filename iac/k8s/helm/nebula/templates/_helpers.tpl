{{- define "nebula.fullname" -}}
{{- .Release.Name | trunc 52 | trimSuffix "-" -}}
{{- end -}}

{{- define "nebula.labels" -}}
app.kubernetes.io/name: nebula
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | quote }}
{{- end -}}

{{- define "nebula.selector" -}}
app.kubernetes.io/name: nebula
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/* The image reference: pinned by digest when one is set, otherwise repository:tag (tag defaults to the chart's appVersion). */}}
{{- define "nebula.image" -}}
{{- if .Values.image.digest -}}
{{ .Values.image.repository }}@{{ .Values.image.digest }}
{{- else -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}
{{- end -}}
{{- end -}}
