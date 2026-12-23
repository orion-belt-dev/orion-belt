package api

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// buildKubernetesAgentManifest returns everything an in-cluster agent needs
// in one file for kubectl apply: the namespace, a Secret with this agent's
// key (and host certificate when the gateway's SSH CA is on), and the
// ServiceAccount, RBAC and Deployment from deploy/kubernetes, with the
// gateway address and agent name filled in. A test keeps those objects in
// line with the shipped manifest.
func buildKubernetesAgentManifest(name, gwHost string, gwPort int, ver, privPEM, hostCertLine string, tags map[string]string) string {
	image := "ghcr.io/orion-belt-dev/orion-belt-agent:latest"
	if ver != "" && ver != "0.0.0" {
		image = "ghcr.io/orion-belt-dev/orion-belt-agent:" + ver
	}
	env := strings.TrimSpace(tags["environment"])
	if env == "" {
		env = "production"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# Orion Belt in-cluster agent %s, generated %s.\n", strconv.Quote(name), time.Now().UTC().Format(time.RFC3339))
	b.WriteString("# This file holds the agent's private key. Apply it, then delete it:\n")
	b.WriteString("#   kubectl apply -f <this file>\n")
	b.WriteString("# The ClusterRole below is everything the agent can do in the cluster.\n")
	b.WriteString("# Narrow \"bind\" with resourceNames to the ClusterRoles you allow in grants.\n")
	b.WriteString(`apiVersion: v1
kind: Namespace
metadata:
  name: orion-belt
---
apiVersion: v1
kind: Secret
metadata:
  name: orion-belt-agent-key
  namespace: orion-belt
type: Opaque
stringData:
  agent_key: |
`)
	for _, line := range strings.Split(strings.TrimSpace(privPEM), "\n") {
		b.WriteString("    " + line + "\n")
	}
	if cert := strings.TrimSpace(hostCertLine); cert != "" {
		// The agent reads <key file>-cert.pub, so the certificate sits next
		// to the key in the same mount.
		fmt.Fprintf(&b, "  agent_key-cert.pub: %s\n", strconv.Quote(cert))
	}
	b.WriteString(`---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: orion-belt-agent
  namespace: orion-belt
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: orion-belt-agent
rules:
  - apiGroups: ["rbac.authorization.k8s.io"]
    resources: ["rolebindings", "clusterrolebindings"]
    verbs: ["get", "list", "create", "update", "delete"]
  - apiGroups: ["rbac.authorization.k8s.io"]
    resources: ["clusterroles"]
    verbs: ["bind"]
    # resourceNames: ["view", "edit", "admin", "cluster-admin"]
  - apiGroups: [""]
    resources: ["users"]
    verbs: ["impersonate"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: orion-belt-agent
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: orion-belt-agent
subjects:
  - kind: ServiceAccount
    name: orion-belt-agent
    namespace: orion-belt
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: orion-belt-agent
  namespace: orion-belt
spec:
  replicas: 1
  strategy:
    type: Recreate
  selector:
    matchLabels:
      app: orion-belt-agent
  template:
    metadata:
      labels:
        app: orion-belt-agent
      annotations:
        # Changes when the agent is registered again, so the pod restarts
        # with the new key.
        orion-belt.dev/registered-at: `)
	b.WriteString(strconv.Quote(time.Now().UTC().Format(time.RFC3339)))
	b.WriteString(`
    spec:
      serviceAccountName: orion-belt-agent
      automountServiceAccountToken: true
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        fsGroup: 65532
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: agent
          image: `)
	b.WriteString(strconv.Quote(image))
	fmt.Fprintf(&b, `
          env:
            - name: ORION_SERVER_HOST
              value: %s
            - name: ORION_SERVER_PORT
              value: %s
            - name: ORION_AGENT_NAME
              value: %s
            - name: ORION_AGENT_ENV
              value: %s
`, strconv.Quote(gwHost), strconv.Quote(strconv.Itoa(gwPort)), strconv.Quote(name), strconv.Quote(env))
	b.WriteString(`            - name: ORION_KUBERNETES
              value: "true"
            - name: ORION_KEY_FILE
              value: /var/run/orion-belt/agent_key
            - name: ORION_STRICT_HOST_KEY_CHECKING
              value: "ask"
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop: ["ALL"]
          resources:
            requests:
              cpu: 20m
              memory: 32Mi
            limits:
              memory: 128Mi
          volumeMounts:
            - name: state
              mountPath: /etc/orion-belt
            - name: key
              mountPath: /var/run/orion-belt
              readOnly: true
      volumes:
        - name: state
          emptyDir: {}
        - name: key
          secret:
            secretName: orion-belt-agent-key
            defaultMode: 0440
`)
	return b.String()
}
