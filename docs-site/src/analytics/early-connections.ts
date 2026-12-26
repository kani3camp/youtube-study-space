const analyticsHost =
	/googletagmanager\.com|google-analytics\.com|analytics\.google\.com|doubleclick\.net|\bgtag\s*\(/i;

/** 開いただけで外へつながるタグ（解析の読み込みと、先につなぐ指示）を抜き出す。 */
export function earlyConnections(html: string): string[] {
	const tags =
		html.match(/<script\b[^>]*>[\s\S]*?<\/script[^>]*>|<(?:link|iframe|img)\b[^>]*>/gi) ?? [];
	return tags.filter(
		(tag) =>
			analyticsHost.test(tag) ||
			(/^<link\b/i.test(tag) && /\brel\s*=\s*["']?[^"'>]*(?:preconnect|dns-prefetch)/i.test(tag))
	);
}
