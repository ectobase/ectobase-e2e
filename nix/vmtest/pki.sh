# shellcheck shell=bash
# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# pki.sh DIR CONTROL HOST=IP...: every certificate of the test, with openssl
# (wrapped by writeShellApplication). What internal/harness/certs.go issues for
# the kind suite, and what kubeadm does for a control plane:
#   DIR/kube/          central's kube-apiserver, its clients and front proxy
#   DIR/cell/          the cell's CA, its apiserver, controllers and admin
#   DIR/etcd/<etcd>/   central's etcd and the cell's: a CA each, its serving certificate and its clients'
#   DIR/providers/     the providers' CA, and each provider's certificate for the cells
#   DIR/host/<host>/   the host's certificate and its volume plugin's
dir=$1 control=$2; shift 2
mkdir -p "$dir"/{kube,etcd,cell,providers,host}

ca() { # DIR NAME
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 7 \
    -keyout "$1/ca.key" -out "$1/ca.crt" -subj "/CN=$2" \
    -addext "keyUsage=critical,keyCertSign,digitalSignature" 2>/dev/null
}
issue() { # CA OUT SUBJECT USAGE [SAN]
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -keyout "$2.key" -out "$2.csr" -subj "$3" 2>/dev/null
  { echo "keyUsage=digitalSignature"; echo "extendedKeyUsage=$4"; [ -z "${5:-}" ] || echo "subjectAltName=$5"; } >"$2.ext"
  openssl x509 -req -in "$2.csr" -CA "$1/ca.crt" -CAkey "$1/ca.key" -CAcreateserial -days 7 -extfile "$2.ext" -out "$2.crt" 2>/dev/null
  rm "$2.csr" "$2.ext"
}
kubeconfig() { # OUT SERVER CA CERT(.crt, .key)
  printf '%s\n' '{"apiVersion": "v1", "kind": "Config", "current-context": "x",' \
    ' "clusters": [{"name": "x", "cluster": {"server": "'"$2"'", "certificate-authority": "'"$3"'"}}],' \
    ' "users": [{"name": "x", "user": {"client-certificate": "'"$4"'.crt", "client-key": "'"$4"'.key"}}],' \
    ' "contexts": [{"name": "x", "context": {"cluster": "x", "user": "x"}}]}' >"$1"
}

k=$dir/kube
ca "$k" kubernetes
issue "$k" "$k/apiserver" "/CN=kube-apiserver" serverAuth "DNS:central.e2e,DNS:localhost,IP:127.0.0.1,IP:$control"
issue "$k" "$k/admin" "/O=system:masters/CN=admin" clientAuth
issue "$k" "$k/front-proxy" "/CN=front-proxy" clientAuth
openssl genrsa -out "$k/sa.key" 2048 2>/dev/null
kubeconfig "$k/admin.kubeconfig" https://127.0.0.1:6443 "$k/ca.crt" "$k/admin"

# Core's chart takes an etcd of one's own only with TLS. Each has a CA of its own, as with the chart's
# etcds: the certificate for one opens nothing at the other.
for n in central cell; do
  e=$dir/etcd/$n
  mkdir -p "$e/mount"
  ca "$e" "etcd-$n-ca"
  issue "$e" "$e/serving" "/CN=etcd" serverAuth,clientAuth "IP:127.0.0.1"
  issue "$e" "$e/client" "/CN=ectobase-apiserver" clientAuth
  cp "$e/client.crt" "$e/mount/tls.crt"
  cp "$e/client.key" "$e/mount/tls.key"
  cp "$e/ca.crt" "$e/mount/ca.crt"
done

c=$dir/cell
ca "$c" cell-ca
issue "$c" "$c/serving" "/CN=ectobase-cell-apiserver" serverAuth "IP:$control"
for p in cell-agent scheduler controller-manager; do
  issue "$c" "$c/$p" "/O=ectobase:cell-${p#cell-}/CN=ectobase:cell-${p#cell-}" clientAuth
done
issue "$c" "$c/admin" "/O=ectobase:cell-admins/CN=e2e-cell-admin" clientAuth
kubeconfig "$c/admin.kubeconfig" "https://$control:9443" "$c/ca.crt" "$c/admin"
# As the charts mount them: tls.crt, tls.key and ca.crt in a directory each.
mount_of() { mkdir -p "$2"; cp "$1.crt" "$2/tls.crt"; cp "$1.key" "$2/tls.key"; cp "$c/ca.crt" "$2/ca.crt"; }
for p in serving cell-agent scheduler controller-manager; do mount_of "$c/$p" "$c/mount/$p"; done
for h in "$@"; do
  d=$dir/host/${h%%=*}
  mkdir -p "$d"
  issue "$c" "$d/hypervisor" "/O=ectobase:hypervisors/CN=system:hypervisor:${h%%=*}" clientAuth,serverAuth "IP:${h#*=}"
  issue "$c" "$d/plugin" "/O=ectobase:volume-plugins/CN=system:volumeplugin:${h%%=*}" codeSigning
  mount_of "$d/hypervisor" "$d/cell"
  mount_of "$d/plugin" "$d/volumeplugin"
done

# A provider's name in every cell is its enforcer's (https://ectobase.dev/operate/providers/#provider-identities); a
# slash in it is escaped for openssl.
p=$dir/providers
ca "$p" providers-ca
for n in 'ceph=volumepool\/ceph-a' 'local-ephemeral=volumepool\/local-ephemeral' 'evpn=evpn.ectobase.dev'; do
  issue "$p" "$p/${n%%=*}" "/O=ectobase:cell-providers/CN=system:provider:${n#*=}" clientAuth
  mkdir -p "$p/mount/${n%%=*}"
  cp "$p/${n%%=*}.crt" "$p/mount/${n%%=*}/tls.crt"
  cp "$p/${n%%=*}.key" "$p/mount/${n%%=*}/tls.key"
done
touch "$dir/ready"
