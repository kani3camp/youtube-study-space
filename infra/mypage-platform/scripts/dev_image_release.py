#!/usr/bin/env python3
"""DEV 専用の入口から、MyPage API のコンテナイメージを DEV の Artifact Registry へ登録(push)する。

目的: AI 用マシンアカウントも使える DEV のイメージ登録を、Terraform の Apply 用の本人情報を使わず、API のイメージ1種類だけに限る。ビルドと検査は資格情報のないジョブで行い、資格情報を持つジョブは封をしたイメージの登録だけを行う。
使われる場面: MyPage DEV Image Release ワークフロー(.github/workflows/mypage-image-authenticated.yml)の build ジョブ(context・build)と push ジョブ(context・push)。
失敗したとき: イメージが登録されず、後続の配備も始まらない。自動の再試行はしない。
なくした場合: DEV 専用の入口(deploy-mypage-api-dev.yml)の build-and-deploy が動かなくなる。オーナー用の入口は image_ops.py を使うため影響しない。
"""
import hashlib
import json
import os
from pathlib import Path
import re
import sys

import foundation_contract as c
import image_ops as images

COMPONENT = c.IMAGE_COMPONENTS["api"]
# build ジョブが渡すイメージの上限。想定外に大きいファイルを読み込まない。
MAX_ARCHIVE = 1024 ** 3


def context(env):
    """Admit only an allowed account's first run of the DEV-only entry on dev."""
    c.need(c.TARGET == "development", "dev-image-target")
    c.need(c.is_dev_dispatch(env, "image"), "dev-image-caller")
    expected = {"GITHUB_REPOSITORY": c.REPOSITORY, "GITHUB_REPOSITORY_ID": "340900071",
                "GITHUB_REPOSITORY_OWNER_ID": "54093651", "GITHUB_EVENT_NAME": "workflow_dispatch",
                "GITHUB_RUN_ATTEMPT": "1", "GITHUB_REF": c.REF} | c.release_dispatcher(env, "image")
    c.need(all(env.get(key) == value for key, value in expected.items()), "dev-image-context")
    c.need(re.fullmatch(r"[a-f0-9]{40}", env.get("GITHUB_SHA", "")) and
           env.get("MYPAGE_IMAGE_EXPECTED_SHA") == env["GITHUB_SHA"], "dev-image-sha")
    c.need(not any(env.get(key) for key in ("AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN")),
           "dev-image-no-aws-credentials")


def write_outputs(env, values):
    with open(env["GITHUB_OUTPUT"], "a", encoding="utf-8") as stream:
        stream.writelines(key + "=" + value + "\n" for key, value in values.items())


def archive_path(env):
    return Path(env["RUNNER_TEMP"]) / "mypage-image" / "image.tar"


def archive_digest(path):
    c.need(path.is_file() and not path.is_symlink() and 0 < path.stat().st_size <= MAX_ARCHIVE, "dev-image-archive")
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def build(env):
    """Build, check offline and seal the image in a job that never holds a cloud credential."""
    context(env)
    images.PHASE = "build"
    tag = images.build_image(env, COMPONENT)
    images.PHASE = "offline-check"
    images.run(["bash", COMPONENT["check"], tag])
    images.PHASE = "archive"
    path = archive_path(env)
    path.parent.mkdir(mode=0o700)
    images.run(["docker", "save", "--output", str(path), tag])
    write_outputs(env, {"archive_sha256": archive_digest(path)})
    print("DEV API image built and checked offline; no cloud credentials used.")


def push(env):
    """Push exactly the sealed image. Runs no repository content other than these scripts."""
    context(env)
    images.PHASE = "archive"
    path = archive_path(env)
    c.need(archive_digest(path) == env.get("MYPAGE_IMAGE_ARCHIVE_SHA256"), "dev-image-archive-digest")
    images.run(["docker", "load", "--input", str(path)])
    tag = images.image_tag(env, COMPONENT)
    labels = json.loads(images.run(["docker", "image", "inspect", "--format", "{{json .Config.Labels}}", tag]))
    c.need(type(labels) is dict and labels.get("org.opencontainers.image.revision") == env["GITHUB_SHA"],
           "dev-image-revision")
    token = env["MYPAGE_IMAGE_ACCESS_TOKEN"]
    images.PHASE = "registry"
    images.require_new_tag(env, COMPONENT, token)
    images.PHASE = "push"
    images.push_image(tag, token)
    images.PHASE = "readback"
    images.publish_digest(env, COMPONENT, tag, token)
    print("DEV API image pushed; immutable exact-source tag verified. No Terraform or deployment.")


def main():
    os.umask(0o077)
    try:
        c.need(sys.argv[1:] in (["context"], ["build"], ["push"]), "dev-image-command")
        if sys.argv[1] == "context":
            context(os.environ)
            write_outputs(os.environ, c.auth_outputs(os.environ, "image"))
        else:
            {"build": build, "push": push}[sys.argv[1]](os.environ)
        return 0
    except Exception as error:
        label = str(error) if type(error) is c.ContractError else "private diagnostics suppressed"
        print("::error::MyPage DEV image STOP at " + images.PHASE + ": " + label + ". No automatic retry.", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
