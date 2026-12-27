# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=sh
#
# Source it at the root of the repository, in bash or zsh, for the environment of
# make demo-up (https://e2e.ectobase.dev/try/):
#
#   . hack/demo-env.sh
#
# kubectl then knows three contexts, each with the namespace e2e: central (the default),
# cell-a and cell-b. Your own ~/.kube/config is not used in this shell, and not changed.
# demo and the other programs of bin/ are on the PATH. $CONDITIONS prints the conditions of
# an object, one a line: kubectl get machine web -o jsonpath="$CONDITIONS"
if [ ! -f .e2e/cell-b-admin.kubeconfig ] || [ ! -f hack/demo-env.sh ]; then
  echo "demo-env: no environment here. Go to the root of the repository, and run make demo-up first." >&2
  return 1
fi
# kind's kubeconfig names its context after the cluster. The first file wins.
cat >.e2e/demo.kubeconfig <<'Y'
apiVersion: v1
kind: Config
contexts:
  - name: central
    context: {cluster: kind-ectobase-e2e, user: kind-ectobase-e2e, namespace: e2e}
current-context: central
Y
chmod 600 .e2e/demo.kubeconfig
export KUBECONFIG="$PWD/.e2e/demo.kubeconfig:$PWD/.e2e/ectobase-e2e.kubeconfig:$PWD/.e2e/cell-a-admin.kubeconfig:$PWD/.e2e/cell-b-admin.kubeconfig"
case ":$PATH:" in
*":$PWD/bin:"*) ;;
*) export PATH="$PWD/bin:$PATH" ;;
esac
export CONDITIONS='{range .status.conditions[*]}{.type}={.status} {.reason}: {.message}{"\n"}{end}'
