# Documentation Site

The public documentation site is built with Docusaurus. Runtime/tool versions and scripts are defined in [`package.json`](./package.json); use that file as the canonical source instead of duplicating version numbers here.

## Setup

```sh
cd docs-site
pnpm install --frozen-lockfile
```

## Local development

```sh
pnpm start
```

## Verification

```sh
pnpm lint
pnpm typecheck
pnpm build
```

Inspect [`package.json`](./package.json) before assuming whether a command modifies files. The current `lint` and `check` scripts are non-writing; `format` and `check:fix` include `--write` and modify the working tree.

## Publication path

The only publication path is GitHub Actions, defined in [`../.github/workflows/deploy-docs.yml`](../.github/workflows/deploy-docs.yml). The site is served by GitHub Pages with **Source = GitHub Actions** (Settings → Pages → Build and deployment); the `gh-pages` branch is no longer used.

- pushes to `main` that change `docs-site/**` or `.github/workflows/deploy-docs.yml` trigger the workflow;
- `workflow_dispatch` can run the same workflow manually, but only a run on `main` reaches the `deploy` job;
- the `build` job (`contents: read`, no persisted checkout credentials) installs dependencies, builds the site, and uploads `docs-site/build` as a one-day Pages artifact (hidden files included);
- the `deploy` job (`pages: write` and `id-token: write` only, no checkout) installs and builds nothing: it only deploys that artifact to the `github-pages` Environment, whose allowed branch must be `main`.

A green run is not proof of publication. After a publish, open the site and confirm that a page changed by the commit shows the new content. `curl -sI https://kani3camp.github.io/youtube-study-space/ | grep -i last-modified` is only a supporting signal.

A documentation PR should normally validate the build and then rely on the repository's branch/release workflow. Do not run a manual production publish just to preview a PR.

## No manual `pnpm deploy`

There is no manual push-to-branch deploy. `docusaurus deploy` writes a branch that Pages (Source = GitHub Actions) never serves, and `pnpm deploy` is otherwise pnpm's own workspace command. To republish, dispatch the workflow on `main` (`workflow_dispatch`); do not re-run an old run, because its artifact expires after one day. Required GitHub-side settings and the Pages rationale are in [`../docs/development/ci-cd-workflows.md`](../docs/development/ci-cd-workflows.md#38-利用ガイドの公開deploy-docsyml).
