#!/usr/bin/env python3
"""レビュー済みのコミットから環境専用のコンテナイメージをビルドし、Artifact Registryへ登録(push)する。

目的: 登録するイメージを、決まったコミット・決まった名前・決まった環境のものだけに限り、AWSやTerraform Stateの認証情報は使わない。
使われる場面: MyPage Foundation Authenticated ワークフロー(.github/workflows/mypage-foundation-authenticated.yml)のイメージビルド用ジョブ(preflight・oidc・build-push)。
失敗したとき: イメージが登録されず、そのジョブが中断される。
なくした場合: 上記ワークフローのイメージビルドが動かなくなる。
"""
import json
import os
import re
import subprocess
import sys

import foundation_contract as c
import foundation_ops as ops
import runtime_contract as runtime

PHASE = "context"
PREFIX = "projects/" + c.PROJECT + "/locations/" + c.REGION + "/repositories/mypage"


def preflight(env):
    c.context(env, "apply", image=True)
    c.image_component(env)
    c.need(env.get("MYPAGE_ROLE") == "apply", "image-role")
    c.need(env.get("MYPAGE_GCP_SERVICE_ACCOUNT") == "mypage-foundation-apply@" + c.PROJECT + ".iam.gserviceaccount.com", "image-identity")
    c.need(re.fullmatch(r"projects/[0-9]+/locations/global/workloadIdentityPools/mypage-foundation/providers/github-actions",
                        env.get("MYPAGE_GCP_WIF_PROVIDER", "")), "image-provider")
    c.need(not any(env.get(key) for key in ("AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN")), "image-no-aws-credentials")


def run(args, *, input_value=None):
    result = subprocess.run(args, cwd=ops.REPO, input=input_value, capture_output=True, text=True, timeout=1200)
    c.need(result.returncode == 0, "image-command")
    return result.stdout


def tag_url(env, component):
    return ("https://artifactregistry.googleapis.com/v1/" + PREFIX + "/packages/" + component["package"] +
            "/tags/" + env["GITHUB_SHA"])


def image_tag(env, component):
    return runtime.IMAGE_REGISTRY + component["package"] + ":" + env["GITHUB_SHA"]


def require_new_tag(env, component, token):
    """Confirm the reviewed registry and that this source has no image yet, before anything is pushed."""
    repository = ops.request("https://artifactregistry.googleapis.com/v1/" + PREFIX, token)
    c.need(repository.get("name") == PREFIX and repository.get("format") == "DOCKER"
           and repository.get("mode") == "STANDARD_REPOSITORY"
           and repository.get("dockerConfig", {}).get("immutableTags") is True, "image-registry")
    try:
        ops.request(tag_url(env, component), token)
    except ops.urllib.error.HTTPError as error:
        c.need(error.code == 404, "image-tag-lookup")
    else:
        c.need(False, "image-tag-already-exists")


def build_image(env, component):
    tag = image_tag(env, component)
    run(["docker", "build", "--platform", "linux/amd64", "--file", component["dockerfile"],
         "--label", "org.opencontainers.image.revision=" + env["GITHUB_SHA"], "--tag", tag, "system"])
    return tag


def push_image(tag, token):
    registry = c.REGION + "-docker.pkg.dev"
    run(["docker", "login", registry, "--username", "oauth2accesstoken", "--password-stdin"], input_value=token)
    try:
        run(["docker", "push", tag])
    finally:
        run(["docker", "logout", registry])


def publish_digest(env, component, tag, token):
    """Read the pushed digest back from the registry and hand only that to the deploy job."""
    package = PREFIX + "/packages/" + component["package"]
    metadata = ops.request(tag_url(env, component), token)
    c.need(re.fullmatch(re.escape(package + "/versions/sha256:") + r"[a-f0-9]{64}", metadata.get("version", "")), "image-digest-readback")
    local_digests = json.loads(run(["docker", "image", "inspect", "--format", "{{json .RepoDigests}}", tag]))
    expected_digest = runtime.IMAGE_REGISTRY + component["package"] + "@" + metadata["version"].rsplit("/", 1)[-1]
    c.need(type(local_digests) is list and expected_digest in local_digests, "image-local-remote-digest")
    output = env.get("GITHUB_OUTPUT")
    if output:
        with open(output, "a", encoding="utf-8") as stream:
            stream.write("image_digest=" + expected_digest + "\n")


def build_push(env):
    global PHASE
    preflight(env)
    token = env["MYPAGE_GCP_ACCESS_TOKEN"]
    component = c.image_component(env)
    PHASE = "registry"
    require_new_tag(env, component, token)
    PHASE = "build"
    tag = build_image(env, component)
    PHASE = "offline-check"
    run(["bash", component["check"], tag])
    PHASE = "push"
    push_image(tag, token)
    PHASE = "readback"
    publish_digest(env, component, tag, token)
    print("Environment-bound image built, checked offline and pushed; immutable exact-source tag verified. No Terraform or deployment.")


def main():
    os.umask(0o077)
    try:
        if sys.argv[1:] == ["preflight"]:
            preflight(os.environ)
        elif sys.argv[1:] == ["oidc"]:
            preflight(os.environ)
            ops.oidc(os.environ, image=True)
        elif sys.argv[1:] == ["build-push"]:
            build_push(os.environ)
        else:
            c.need(False, "image-command-selection")
        return 0
    except c.ContractError as error:
        print("MyPage image STOP at " + PHASE + "; check=" + str(error) + ".", file=sys.stderr)
    except Exception:
        print("MyPage image STOP at " + PHASE + "; private diagnostics suppressed.", file=sys.stderr)
    return 1


if __name__ == "__main__":
    raise SystemExit(main())
