import assert from 'node:assert/strict';
import { it } from 'node:test';
import { earlyConnections } from './early-connections.ts';

it('判定より先に Google の解析へつながるタグを見つける', () => {
	for (const tag of [
		'<link rel="preconnect" href="https://www.google-analytics.com">',
		'<link href=//example.test rel=dns-prefetch>',
		'<link rel="preload" as="script" href="https://www.googletagmanager.com/gtag/js?id=G-X">',
		'<script async src="https://www.googletagmanager.com/gtag/js?id=G-X"></script>',
		'<script>function gtag(){dataLayer.push(arguments)}\ngtag("js", new Date())</script>',
		'<script>gtag("js", new Date())</script\t\n x>',
		'<iframe src="https://www.googletagmanager.com/ns.html">',
	])
		assert.deepEqual(earlyConnections(`<head>${tag}</head>`), [tag]);
});

it('自分のファイルと、説明のページのリンクは見逃す', () => {
	const html =
		'<link rel="stylesheet" href="/a.css"><script src="/a.js"></script><a href="https://tools.google.com/dlpage/gaoptout">';
	assert.deepEqual(earlyConnections(html), []);
});
