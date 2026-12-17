"""MyPage の S04 ログ除外は、値を変えない初回の取り込みと、変更のない状態だけを通す。

この除外が狭まる・無効になる・消えると、機微な値がログに残る。通常経路の一般的な
create / update / delete の許可には任せず、ここで拒否する。
"""
TYPE = 'google_logging_project_exclusion'
ADDRESS = f'module.mypage_request_log_exclusion.{TYPE}.sensitive_request_url[0]'
NAME = 'mypage-sensitive-request-url'


def import_id(project):
    return f'projects/{project}/exclusions/{NAME}'


def adopts(item, project):
    """初回の取り込みなら True。変更のない管理済みの除外と無関係な資源は False。ほかは拒否する。"""
    if item.get('type') != TYPE and item.get('address') != ADDRESS:
        return False
    change = item['change']
    after, importing = change.get('after'), change.get('importing')
    if not (item.get('address') == ADDRESS
            and item.get('type') == TYPE
            and item.get('mode') == 'managed'
            and item.get('provider_name') == 'registry.terraform.io/hashicorp/google'
            and change['actions'] == ['no-op']
            and type(after) is dict and change.get('before') == after
            and after.get('disabled') is False
            and importing in (None, {'id': import_id(project)})):
        raise ValueError('S04 ログ除外の変更は許可されていません')
    return importing is not None
