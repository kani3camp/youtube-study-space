package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func svgWith(inner string) string {
	return `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 10 10">` + inner + `</svg>`
}

func TestValidateSVG_AcceptsAllowedDrawing(t *testing.T) {
	tests := map[string]string{
		"図形とグラデーションと内部参照":              validSVG,
		"use で同じファイルの図形を参照":            svgWith(`<defs><path id="p" d="M0 0h5v5z"/></defs><use xlink:href="#p" x="1"/><use href="#p"/>`),
		"マスクとクリップ":                     svgWith(`<defs><clipPath id="c"><rect width="5" height="5"/></clipPath><mask id="m"><rect width="9" height="9" fill="#fff"/></mask></defs><g clip-path="url(#c)" mask="url(#m)"><path d="M0 0L5 5"/></g>`),
		"style の overflow と mask-type": svgWith(`<g style="overflow:visible;"><mask id="m" style="mask-type:alpha"><rect width="1" height="1"/></mask></g>`),
		"title と desc の文字":             svgWith(`<title>見本</title><desc>説明</desc>`),
		"XML 宣言とコメント":                  "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<!-- Generator -->\n" + svgWith(`<g xml:space="preserve"/>`),
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Empty(t, validateSVG([]byte(body)))
		})
	}
}

func TestValidateSVG_RejectsEachDangerousOrBrokenForm(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{"スクリプト要素", svgWith(`<script>alert(1)</script>`), "使えない要素 <script>"},
		{"style 要素", svgWith(`<style>@import url(https://x.invalid/a.css);</style>`), "使えない要素 <style>"},
		{"foreignObject", svgWith(`<foreignObject><div/></foreignObject>`), "使えない要素 <foreignObject>"},
		{"外部の画像要素", svgWith(`<image href="https://x.invalid/a.png"/>`), "使えない要素 <image>"},
		{"リンク要素", svgWith(`<a href="https://x.invalid/"><path d="M0 0"/></a>`), "使えない要素 <a>"},
		{"アニメーション要素", svgWith(`<animate attributeName="x" to="1"/>`), "使えない要素 <animate>"},
		{"フィルター要素", svgWith(`<filter id="f"/>`), "使えない要素 <filter>"},
		{"イベント属性", svgWith(`<path d="M0 0" onload="alert(1)"/>`), "イベント属性 onload"},
		{"大文字のイベント属性", svgWith(`<path d="M0 0" onClick="x"/>`), "イベント属性 onClick"},
		{"ルートのイベント属性", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1" onload="x()"/>`, "イベント属性 onload"},
		{"外部への href", svgWith(`<use xlink:href="https://x.invalid/a.svg#p"/>`), "外部または不正な href"},
		{"相対パスの href", svgWith(`<use href="other.svg#p"/>`), "外部または不正な href"},
		{"javascript: の href", svgWith(`<use href="javascript:alert(1)"/>`), "外部または不正な href"},
		{"use 以外の href", svgWith(`<path d="M0 0" href="#a"/>`), "href が使えるのは"},
		{"外部への url()", svgWith(`<path d="M0 0" fill="url(https://x.invalid/a.svg#g)"/>`), "使えません"},
		{"style の中の外部 url()", svgWith(`<path d="M0 0" style="fill:url('//x.invalid/a')"/>`), "使えません"},
		{"style の中の data:", svgWith(`<path d="M0 0" style="fill:url(data:image/svg+xml;base64,AAAA)"/>`), "使えません"},
		{"style の知らない項目", svgWith(`<path d="M0 0" style="behavior:url(#x)"/>`), "使えない項目 behavior"},
		{"style の @import", svgWith(`<path d="M0 0" style="fill:red;@import url(#a)"/>`), "style 属性に"},
		{"参照先がない id", svgWith(`<use href="#nothing"/>`), "参照先 #nothing が、ファイルの中にありません"},
		{"参照先がない url()", svgWith(`<path d="M0 0" fill="url(#nothing)"/>`), "参照先 #nothing"},
		{"知らない属性", svgWith(`<path d="M0 0" data-x="1"/>`), "使えない属性 data-x"},
		{"別の名前空間の属性", svgWith(`<path d="M0 0" xlink:role="x"/>`), "使えない属性 role"},
		{"別の名前空間の宣言", `<svg xmlns="http://www.w3.org/2000/svg" xmlns:h="http://www.w3.org/1999/xhtml" viewBox="0 0 1 1"/>`, "使えない名前空間の宣言"},
		{"SVG でない名前空間の要素", `<svg xmlns="http://www.w3.org/2000/svg" xmlns:h="http://www.w3.org/1999/xhtml" viewBox="0 0 1 1"><h:b/></svg>`, "使えない名前空間の宣言"},
		{"ルートが svg でない", `<html xmlns="http://www.w3.org/1999/xhtml"/>`, "<svg> ではありません"},
		{"名前空間なしのルート", `<svg viewBox="0 0 1 1"/>`, "<svg> ではありません"},
		{"viewBox がない", `<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"/>`, "viewBox がない"},
		{"viewBox が数字4つでない", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10"/>`, "viewBox がない"},
		{"viewBox の幅が0", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 0 10"/>`, "viewBox がない"},
		{"DOCTYPE と ENTITY", `<!DOCTYPE svg [<!ENTITY a "b">]>` + svgWith(``), "DOCTYPE や ENTITY"},
		{"xml-stylesheet", `<?xml-stylesheet href="a.css"?>` + svgWith(``), "処理命令"},
		{"要素の外の文字", svgWith(`text<path d="M0 0"/>`), "文字は <title> と <desc>"},
		{"閉じていない", `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"><g></svg>`, "XML として読めません"},
		{"XML ではない", `not xml`, "svg"},
		{"空", ``, "<svg> がありません"},
		{"UTF-8 以外の宣言", `<?xml version="1.0" encoding="shift_jis"?>` + svgWith(``), "XML として読めません"},
		{"大きすぎる", svgWith(`<!--` + strings.Repeat("x", maxSVGBytes) + `-->`), "上限"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			problems := validateSVG([]byte(tc.body))

			assert.NotEmpty(t, problems)
			assert.Contains(t, strings.Join(problems, "\n"), tc.want)
		})
	}
}

func TestValidateSVG_ProblemsDoNotEchoLongContent(t *testing.T) {
	problems := validateSVG([]byte(svgWith(`<use href="https://` + strings.Repeat("a", 500) + `.invalid/"/>`)))

	for _, p := range problems {
		assert.Less(t, len([]rune(p)), 200)
	}
}

// 参照を持てる値は、許した書式（none・色・url(#id)・変換など）だけにする。
// url() を使わない外部参照（image-set など）も、属性と style のどちらでも落ちる。
func TestValidateSVG_RejectsReferencesWithoutUrlFunction(t *testing.T) {
	tests := []struct{ name, body string }{
		{"mask の image-set（属性）", svgWith(`<g mask='image-set("https://x.invalid/a.png" 1x)'/>`)},
		{"mask の image-set（style）", svgWith(`<g style='mask:image-set("https://x.invalid/a.png" 1x)'/>`)},
		{"fill の image-set", svgWith(`<path d="M0 0" fill="image-set(url(#g) 1x)"/>`)},
		{"fill の -webkit-image-set", svgWith(`<path d="M0 0" style="fill:-webkit-image-set('a.png' 1x)"/>`)},
		{"clip-path の cross-fade", svgWith(`<g clip-path="cross-fade(url(#a), url(#b), 50%)"/>`)},
		{"fill の url の後ろに外部", svgWith(`<defs><linearGradient id="g"/></defs><path d="M0 0" fill="url(#g) url(https://x.invalid/a)"/>`)},
		{"fill の env 関数", svgWith(`<path d="M0 0" fill="env(x)"/>`)},
		{"色以外のもの", svgWith(`<path d="M0 0" stroke="var(--x)"/>`)},
		{"数値の属性に関数", svgWith(`<path d="M0 0" stroke-width="calc(1px + attr(x))"/>`)},
		{"style の数値に関数", svgWith(`<path d="M0 0" style="opacity:image-set('a.png' 1x)"/>`)},
		{"transform の url", svgWith(`<g transform="url(#a)"/>`)},
		{"引用符つきの値", svgWith(`<path d="M0 0" fill="'red'"/>`)},
		{"!important", svgWith(`<path d="M0 0" style="fill:red !important"/>`)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.NotEmpty(t, validateSVG([]byte(tc.body)))
		})
	}
}

func TestValidateSVG_AcceptsAllowedValueForms(t *testing.T) {
	body := svgWith(`<defs><linearGradient id="g"><stop offset="50%" stop-color="rgba(1, 2, 3, 0.5)"/></linearGradient>` +
		`<clipPath id="c"><rect width="1" height="1"/></clipPath></defs>` +
		`<g fill="#fff" stroke="none" transform="translate(1 2) rotate(45)" clip-path="url(#c)" mask="none">` +
		`<path d="M0,0 L1.5e-1 -2z" fill="url(#g) red" style="stroke:hsl(10, 50%, 50%);stroke-dasharray:1,2;enable-background:new 0 0 10 10;fill-rule:evenodd"/></g>`)

	assert.Empty(t, validateSVG([]byte(body)))
}

func TestValidateSVG_RequiresExactlyOneRootAndNothingAround(t *testing.T) {
	one := svgWith(``)
	tests := map[string]string{
		"svg が2つ":     one + one,
		"後ろに別の要素":     one + `<g/>`,
		"前に別の要素":      `<g/>` + one,
		"後ろに文字":       one + `x`,
		"前に文字":        `x` + one,
		"svg の入れ子の外に": `<g>` + one + `</g>`,
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			assert.NotEmpty(t, validateSVG([]byte(body)))
		})
	}
}
