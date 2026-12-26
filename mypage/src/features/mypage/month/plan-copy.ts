// 今月より前の月へ移るボタンを出すか。サーバーが誰にも今月より前の月を許可しない間は、押しても断られるだけなので出さない。
// サーバーのPremiumGateが許可を始めるときに、trueにする。
export const SHOW_PAST_MONTHS: boolean = false
// 今月より前の月をサーバーが断ったときの案内。見られないことだけを伝え、有料かどうか・値段・公開時期には触れない。
export const PAST_MONTH_NOTICE = '今月より前の記録は、いまは見られません。'
