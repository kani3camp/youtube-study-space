"""MyPage の既存 S04 ログ除外だけを、値を変えずに取り込む通常経路の例外。

`no-op` の取り込みは、実物の filter・disabled が宣言と一致することを Terraform 自身が
示した計画だけを指す。差分のある取り込み（update / replace）はここでは許可しない。
"""
ADDRESS = 'module.mypage_request_log_exclusion.google_logging_project_exclusion.sensitive_request_url[0]'
NAME = 'mypage-sensitive-request-url'


def import_id(project):
    return f'projects/{project}/exclusions/{NAME}'


def allows(item, project):
    """この取り込みが、対象 project の既存除外の値を保つ取り込みである場合だけ True。"""
    change = item.get('change', {})
    return (change.get('importing') == {'id': import_id(project)}
            and change.get('actions') == ['no-op']
            and change.get('before') == change.get('after')
            and item.get('address') == ADDRESS
            and item.get('type') == 'google_logging_project_exclusion'
            and item.get('mode') == 'managed'
            and item.get('provider_name') == 'registry.terraform.io/hashicorp/google')
