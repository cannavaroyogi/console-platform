{{- define "dc.name" -}}devconsole{{- end -}}
{{- define "dc.fullname" -}}{{ .Release.Name | trunc 40 | trimSuffix "-" }}{{- end -}}
{{- define "dc.labels" -}}
app.kubernetes.io/name: devconsole
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version }}
{{- end -}}
{{- define "dc.selector" -}}
app.kubernetes.io/name: devconsole
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: api
{{- end -}}
{{- define "dc.dbHost" -}}
{{- if .Values.database.host -}}{{ .Values.database.host }}{{- else -}}{{ include "dc.fullname" . }}-postgres.{{ .Release.Namespace }}.svc.cluster.local{{- end -}}
{{- end -}}
{{- define "dc.dbSecret" -}}
{{- if .Values.database.existingSecret -}}{{ .Values.database.existingSecret }}{{- else -}}{{ include "dc.fullname" . }}-db{{- end -}}
{{- end -}}
{{- define "dc.redisSecret" -}}
{{- if .Values.redis.existingSecret -}}{{ .Values.redis.existingSecret }}{{- else -}}{{ include "dc.fullname" . }}-redis{{- end -}}
{{- end -}}
