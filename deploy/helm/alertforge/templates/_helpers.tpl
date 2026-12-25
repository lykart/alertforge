{{- define "alertforge.image" -}}
{{- printf "%s:%s" .Values.image.repository (default .Chart.AppVersion .Values.image.tag) -}}
{{- end -}}

{{- define "alertforge.name" -}}
{{- default .Chart.Name .Values.fullnameOverride -}}
{{- end -}}

{{- define "alertforge.selector" -}}
app.kubernetes.io/name: alertforge
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end -}}

{{- define "alertforge.driver" -}}
{{- dig "storage" "state" "driver" "sqlite" .Values.config -}}
{{- end -}}

{{- define "alertforge.config" -}}
{{- $ports := .Values.service.ports -}}
{{- $server := dict "listen" (printf ":%v" $ports.http.targetPort) -}}
{{- if $ports.internal -}}
{{- $_ := set $server "internal_listen" (printf ":%v" $ports.internal.targetPort) -}}
{{- end -}}
{{- $base := dict "apiVersion" "alertforge.io/v1alpha1" "kind" "Configuration" "server" $server -}}
{{- $cfg := mergeOverwrite $base (deepCopy .Values.config) -}}
{{- with $cfg.server.route_prefix -}}
{{- if ne . (clean .) }}{{ fail "config.server.route_prefix must be a clean absolute path" }}{{ end -}}
{{- end -}}
{{- if ne $cfg.server.listen (printf ":%v" $ports.http.targetPort) -}}
{{- fail "config.server.listen must match service.ports.http.targetPort (:port)" -}}
{{- end -}}
{{- if or (and $cfg.server.internal_listen (not $ports.internal)) (and $ports.internal (ne $cfg.server.internal_listen (printf ":%v" $ports.internal.targetPort))) -}}
{{- fail "config.server.internal_listen requires a matching service.ports.internal" -}}
{{- end -}}
{{- if eq (include "alertforge.driver" .) "sqlite" -}}
{{- $storage := default dict $cfg.storage -}}
{{- $state := mergeOverwrite (dict "driver" "sqlite" "path" "/data/alertforge.db") (default dict $storage.state) -}}
{{- if not (hasPrefix "/data/" (clean $state.path)) -}}{{ fail "SQLite path must be under /data/" }}{{- end -}}
{{- $_ := set $storage "state" $state -}}
{{- $_ := set $cfg "storage" $storage -}}
{{- else if $cfg.storage.history -}}
{{- fail "separate history requires SQLite state" -}}
{{- end -}}
{{- range $db := list $cfg.storage.state $cfg.storage.history -}}
{{- if and $db (eq $db.driver "postgres") -}}
{{- $dsn := clean $db.dsn_file -}}
{{- $mounted := and $.Values.existingSecret (eq (dir $dsn) "/run/secrets") -}}
{{- range $.Values.extraVolumeMounts -}}
{{- $mount := clean .mountPath -}}
{{- if or (eq $mount $dsn) (hasPrefix (printf "%s/" $mount) $dsn) -}}
{{- $mounted = true -}}
{{- end -}}
{{- end -}}
{{- if not $mounted }}{{ fail "PostgreSQL requires a DSN from existingSecret or extraVolumeMounts" }}{{ end -}}
{{- end -}}
{{- end -}}
{{- if and (not $ports.internal) (dig "server" "tls" "client_ca_file" "" $cfg) -}}
{{- fail "mTLS requires an internal port for probes" -}}
{{- end -}}
{{- if ne (dig "auth" "probes" "type" (dig "auth" "default" "type" "none" $cfg) $cfg) "none" -}}
{{- fail "set config.auth.probes.type=none for kubelet probes" -}}
{{- end -}}
{{- toYaml $cfg -}}
{{- end -}}

{{- define "alertforge.operationalPort" -}}
{{- if .Values.service.ports.internal }}internal{{ else }}http{{ end -}}
{{- end -}}

{{- define "alertforge.operationalPrefix" -}}
{{- if not .Values.service.ports.internal -}}
{{- trimSuffix "/" (dig "server" "route_prefix" "" .Values.config) -}}
{{- end -}}
{{- end -}}

{{- define "alertforge.operationalScheme" -}}
{{- if and (not .Values.service.ports.internal) (dig "server" "tls" nil .Values.config) }}HTTPS{{ else }}HTTP{{ end -}}
{{- end -}}
