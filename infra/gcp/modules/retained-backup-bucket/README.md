# Retained Firestore export backup bucket

Own bucket infrastructure metadata only. Objects, backup data and IAM stay outside this module. `force_destroy=false` and `prevent_destroy` protect the retained bucket; import must have no create/update/delete/replacement/drift.

PAP is canonical `enforced`. The development PAP repair is an independent, approved operator change before import. Preserve existing UBLA, default holds, requester-pays, absent versioning/website/CORS/encryption override, and seven-day soft delete. Lifecycle is absent unless `expire_after_days` is set. Inventory must reject unrepresented metadata before import; do not hide differences with `ignore_changes`.

Location/class/retention are inputs: development ASIA-SOUTHEAST2 / STANDARD / no retention; production ASIA-NORTHEAST2 / COLDLINE / unlocked 93-day retention. Mock plans cover both; this wave instantiates/imports development only. Production Terraform remains disabled.

Provider Read requires `storage.buckets.get` only; no object read/write, IAM, list, create/update/delete or production grant is needed. Additional CI metadata permissions require separate approval. Keep the provider's imported local deletion-policy default to avoid mixing a state-only update into an import-only wave.

## Automatic expiration

`expire_after_days` adds one Delete rule by object age; `expire_storage_classes` limits it to the listed classes. Both are unset by default. The module rejects a retention policy longer than the expiration age. It also rejects settings whose estimated total exceeds 30 days (age + one assumed day of asynchronous lifecycle delay + soft delete). Google publishes no upper bound for that delay: this checks the settings, and does not guarantee when an object disappears.

Every lifecycle condition is declared, including unused ones. The provider reads them back as zero values, and an omitted one would appear as drift after the apply.

Adding a rule also acts on objects that already exist and match it, including noncurrent ones. Shortening the retention policy also applies to existing objects. A normal Plan accepts either only with its exact resulting values approved in `normal-operations.json`. For production, follow the [staged procedure](../../docs/production-readiness.md#本番のバックアップの保持期間を短くする).
