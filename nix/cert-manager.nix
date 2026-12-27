# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0
#
# cert-manager, which issues every certificate of the environment: its upstream manifest and images,
# pinned. The version is the one that core tests with (hack/cert-manager-smoke.sh there). The
# images are loaded into the infra node (harness.InstallCertManager) and never pulled. The one that
# solves ACME challenges is left out, as no Issuer here uses ACME.
{ pkgs }:
let
  version = "v1.22.0";
  pull = name: imageDigest: hash: pkgs.dockerTools.pullImage {
    imageName = "quay.io/jetstack/cert-manager-${name}";
    inherit imageDigest hash;
    finalImageName = "quay.io/jetstack/cert-manager-${name}";
    finalImageTag = version;
  };
in
{
  cert-manager-manifest = pkgs.runCommand "cert-manager-${version}.yaml"
    {
      src = pkgs.fetchurl {
        url = "https://github.com/cert-manager/cert-manager/releases/download/${version}/cert-manager.yaml";
        hash = "sha256-MZiNQLgJ4qBzk8P7y5VGAbwmL7UOLGv7OU+Kz1ejSP0=";
      };
    } ''
    substitute $src $out --replace-fail 'imagePullPolicy: IfNotPresent' 'imagePullPolicy: Never'
  '';

  image-cert-manager-controller = pull "controller"
    "sha256:cf1702d844d598bb53e8a4dd4effe4f841b3794859283f82fb8f450dd0e46802"
    "sha256-VQ/IPqTYKRvt36NUlLZ1w6cdXht2R6O6P54MlmA7+Zw=";
  image-cert-manager-cainjector = pull "cainjector"
    "sha256:bdadc8b553f396f148ad62586b573f8faf47a1e4fc4891114374e1ac387aa7ca"
    "sha256-cyYTl30sCmplEZzoKLKAGoWT2YR0finhJ7z6rmQ3cgg=";
  image-cert-manager-webhook = pull "webhook"
    "sha256:22153db422d5069ee492b77d62891e4b8b9ab9dd11f18eaee0ff24d4af89ee5b"
    "sha256-u6JW2gHtAxaaT7rgy8l4oYIHg1SUpVKFIwXiYkXYw88=";
}
