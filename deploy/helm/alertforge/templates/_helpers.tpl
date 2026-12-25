{{- define "alertforge.image" -}}
{{- printf "%s:%s" .Values.image.repository (default .Chart.AppVersion .Values.image.tag) -}}
{{- end -}}

{{- define "alertforge.name" -}}
{{- printf "af-%s" .Release.Name -}}
{{- end -}}

{{- define "alertforge.selector" -}}
app.kubernetes.io/name: alertforge
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end -}}
