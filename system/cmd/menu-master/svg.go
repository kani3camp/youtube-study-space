package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// maxSVGBytes は、1枚の SVG の大きさの上限。
const maxSVGBytes = 300 * 1000

const (
	svgNamespace   = "http://www.w3.org/2000/svg"
	xlinkNamespace = "http://www.w3.org/1999/xlink"
	xmlNamespace   = "http://www.w3.org/XML/1998/namespace"
)

// svgElements は、通してよい要素。スクリプト・外部参照・埋め込み（script / style / image /
// foreignObject / a / filter など）は、ここに無いので落ちる。
var svgElements = setOf(
	"svg", "g", "defs", "title", "desc",
	"path", "circle", "ellipse", "rect", "line", "polyline", "polygon",
	"linearGradient", "radialGradient", "stop", "clipPath", "mask", "use",
)

// svgAttributes は、通してよい属性（名前空間なし）。on で始まるイベント属性は含めない。
var svgAttributes = setOf(
	"id", "transform", "style", "version", "viewBox", "preserveAspectRatio",
	"x", "y", "width", "height", "d", "cx", "cy", "r", "rx", "ry", "x1", "y1", "x2", "y2", "points",
	"fill", "fill-opacity", "fill-rule", "clip-rule", "opacity",
	"stroke", "stroke-width", "stroke-linecap", "stroke-linejoin", "stroke-miterlimit",
	"stroke-dasharray", "stroke-dashoffset", "stroke-opacity",
	"stop-color", "stop-opacity", "offset",
	"gradientUnits", "gradientTransform", "spreadMethod", "fx", "fy",
	"maskUnits", "maskContentUnits", "clipPathUnits", "clip-path", "mask", "display",
)

// svgStyleProperties は、style 属性に書いてよい項目。
var svgStyleProperties = setOf(
	"fill", "fill-opacity", "fill-rule", "clip-rule", "opacity",
	"stroke", "stroke-width", "stroke-linecap", "stroke-linejoin", "stroke-miterlimit",
	"stroke-dasharray", "stroke-dashoffset", "stroke-opacity",
	"stop-color", "stop-opacity", "enable-background", "display", "mix-blend-mode", "isolation",
	"clip-path", "mask", "mask-type", "overflow",
)

// hrefElements は、内部参照（href）を持ってよい要素。
var hrefElements = setOf("use", "linearGradient", "radialGradient")

// 参照を持てる値は、次の書式だけを通す（それ以外の関数・引用符・url() は、外部を指しうるので落とす）。
const (
	idPattern    = `[A-Za-z_][A-Za-z0-9_.:-]*`
	colorPattern = `(?:[A-Za-z]+|#[0-9A-Fa-f]{3,8}|(?:rgb|rgba|hsl|hsla)\([0-9eE.,%\s/+-]*\))`
)

var (
	internalIDPattern = regexp.MustCompile(`^#` + idPattern + `$`)
	// 塗り: none・色・url(#id)（あとに代わりの色を続けてもよい）。
	paintPattern = regexp.MustCompile(`^(?:` + colorPattern + `|url\(#(` + idPattern + `)\)(?:\s+` + colorPattern + `)?)$`)
	// clip-path と mask: none か url(#id)。
	referencePattern = regexp.MustCompile(`^(?:none|url\(#(` + idPattern + `)\))$`)
	// transform: 決まった変換の関数と数字だけ。
	transformPattern = regexp.MustCompile(`^(?:\s*(?:matrix|translate|scale|rotate|skewX|skewY)\s*\(\s*[0-9eE.,+\s-]*\)[\s,]*)+$`)
	// そのほか（長さ・数字・キーワード・パスのデータなど）: 括弧・引用符・: ; ! \ を含まない。
	plainValuePattern = regexp.MustCompile(`^[A-Za-z0-9\s.,+%#_-]*$`)
)

type valueKind int

const (
	valuePlain valueKind = iota
	valuePaint
	valueReference
	valueTransform
)

// valueKinds は、plain 以外の書式で検査する属性（と style の項目）。
var valueKinds = map[string]valueKind{
	"fill": valuePaint, "stroke": valuePaint, "stop-color": valuePaint,
	"clip-path": valueReference, "mask": valueReference,
	"transform": valueTransform, "gradientTransform": valueTransform,
}

func setOf(values ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(values))
	for _, v := range values {
		set[v] = struct{}{}
	}
	return set
}

// validateSVG は SVG を XML として読み、許した要素・属性・内部参照だけで書かれているかを検査する。
// 戻り値は、見つけた問題を直し方つきで並べたもの。空なら通る。
func validateSVG(body []byte) []string {
	if len(body) > maxSVGBytes {
		return []string{fmt.Sprintf("大きさが %d バイトあり、上限 %d バイトを超えています。絵を簡単にして小さくしてください", len(body), maxSVGBytes)}
	}

	check := &svgCheck{ids: map[string]struct{}{}, problems: map[string]struct{}{}}
	decoder := xml.NewDecoder(bytes.NewReader(body))
	// 文字コードの別名は解釈しない。UTF-8 以外は読めずに落ちる。
	decoder.Strict = true

	depth := 0
	roots := 0
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return []string{"XML として読めません（" + sanitizeXMLError(err) + "）。SVG ファイルが壊れていないか確かめてください"}
		}
		switch t := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				roots++
				if roots > 1 {
					check.add("いちばん外側に要素が2つ以上あります。<svg> は1つだけにしてください")
				} else {
					check.root(t)
				}
			}
			depth++
			check.element(t)
		case xml.EndElement:
			depth--
			check.stack = check.stack[:len(check.stack)-1]
		case xml.CharData:
			if depth == 0 || !check.textAllowed() {
				if len(bytes.TrimSpace(t)) > 0 {
					check.add("要素の外か、文字を持てない要素の中に文字があります。文字は <title> と <desc> の中だけに書けます")
				}
			}
		case xml.Directive:
			check.add("DOCTYPE や ENTITY の宣言があります（外部の内容を読み込ませる経路になります）。宣言を消してください")
		case xml.ProcInst:
			if t.Target != "xml" {
				check.add("XML の宣言以外の処理命令（<?" + t.Target + " …?>）があります。消してください")
			}
		}
	}
	if roots == 0 {
		check.add("XML の中に <svg> がありません")
	}
	check.resolveReferences()
	return check.list()
}

func sanitizeXMLError(err error) string {
	// 本文の一部を含みうるため、行番号だけを残す。
	var syntax *xml.SyntaxError
	if errors.As(err, &syntax) {
		return "行 " + strconv.Itoa(syntax.Line) + " 付近の書き方の誤り"
	}
	return "書き方の誤り"
}

type svgCheck struct {
	stack    []string
	ids      map[string]struct{}
	refs     []string // 内部参照（#id）。定義が後に出てもよいので、最後に照合する
	problems map[string]struct{}
}

func (c *svgCheck) add(problem string) { c.problems[problem] = struct{}{} }

func (c *svgCheck) list() []string {
	out := make([]string, 0, len(c.problems))
	for p := range c.problems {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func (c *svgCheck) textAllowed() bool {
	if len(c.stack) == 0 {
		return false
	}
	top := c.stack[len(c.stack)-1]
	return top == "title" || top == "desc"
}

func (c *svgCheck) root(start xml.StartElement) {
	if start.Name.Space != svgNamespace || start.Name.Local != "svg" {
		c.add("いちばん外側の要素が、SVG 名前空間の <svg> ではありません")
		return
	}
	var viewBox string
	for _, attr := range start.Attr {
		if attr.Name.Space == "" && attr.Name.Local == "viewBox" {
			viewBox = attr.Value
		}
	}
	if !validViewBox(viewBox) {
		c.add("<svg> に viewBox がない、または「x y 幅 高さ」の数字4つになっていません（幅と高さは0より大きい値）。例: viewBox=\"0 0 512 512\"")
	}
}

func validViewBox(value string) bool {
	fields := strings.FieldsFunc(value, func(r rune) bool { return r == ' ' || r == ',' || r == '\t' || r == '\n' || r == '\r' })
	if len(fields) != 4 {
		return false
	}
	numbers := make([]float64, 4)
	for i, f := range fields {
		n, err := strconv.ParseFloat(f, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return false
		}
		numbers[i] = n
	}
	return numbers[2] > 0 && numbers[3] > 0
}

func (c *svgCheck) element(start xml.StartElement) {
	name := start.Name.Local
	c.stack = append(c.stack, name)
	if start.Name.Space != svgNamespace {
		c.add("SVG 名前空間でない要素 <" + name + "> があります。SVG の要素だけにしてください")
		return
	}
	if _, ok := svgElements[name]; !ok {
		c.add("使えない要素 <" + name + "> があります。スクリプト・外部参照・埋め込みにあたる要素は使えません。図形（path など）に置き換えてください")
		return
	}
	for _, attr := range start.Attr {
		c.attribute(name, attr)
	}
}

func (c *svgCheck) attribute(element string, attr xml.Attr) {
	space, local := attr.Name.Space, attr.Name.Local
	label := local
	if space != "" && space != xlinkNamespace && space != xmlNamespace && space != "xmlns" {
		c.add("名前空間つきの属性 " + local + " があります。使えません")
		return
	}
	switch {
	case space == "xmlns" || (space == "" && local == "xmlns"):
		// 名前空間の宣言。SVG と xlink 以外は、参照先を増やすので許さない。
		if attr.Value != svgNamespace && attr.Value != xlinkNamespace {
			c.add("使えない名前空間の宣言（" + shorten(attr.Value) + "）があります")
		}
		return
	case space == xmlNamespace && local == "space":
		return
	case local == "href" && (space == "" || space == xlinkNamespace):
		if _, ok := hrefElements[element]; !ok {
			c.add("<" + element + "> に href があります。href が使えるのは <use> とグラデーションだけです")
			return
		}
		if !internalIDPattern.MatchString(attr.Value) {
			c.add("外部または不正な href（" + shorten(attr.Value) + "）があります。同じファイル内の #id だけを参照できます")
			return
		}
		c.refs = append(c.refs, attr.Value[1:])
		return
	case space != "":
		c.add("使えない属性 " + label + " があります")
		return
	}

	if strings.HasPrefix(strings.ToLower(local), "on") {
		c.add("イベント属性 " + local + " があります。スクリプトが動くので使えません。消してください")
		return
	}
	if _, ok := svgAttributes[local]; !ok {
		c.add("使えない属性 " + local + " があります。必要なら、図形の書き方を変えてください")
		return
	}
	if local == "id" {
		c.ids[attr.Value] = struct{}{}
		return
	}
	if local == "style" {
		c.style(attr.Value)
		return
	}
	c.value(local, attr.Value)
}

func (c *svgCheck) style(value string) {
	for _, declaration := range strings.Split(value, ";") {
		declaration = strings.TrimSpace(declaration)
		if declaration == "" {
			continue
		}
		property, propertyValue, found := strings.Cut(declaration, ":")
		property = strings.ToLower(strings.TrimSpace(property))
		if !found {
			c.add("style 属性に、「項目: 値」の形でない記述があります")
			continue
		}
		if _, ok := svgStyleProperties[property]; !ok {
			c.add("style 属性に、使えない項目 " + shorten(property) + " があります")
			continue
		}
		c.value(property, propertyValue)
	}
}

// value は、属性（と style の項目）の値が、許した書式かを検査する。属性と style で同じ規則を使う。
func (c *svgCheck) value(name, value string) {
	value = strings.TrimSpace(value)
	switch valueKinds[name] {
	case valuePaint:
		match := paintPattern.FindStringSubmatch(value)
		if match == nil {
			c.add("属性 " + name + " の値 " + quote(value) + " は使えません。使えるのは none・色・url(#id)（同じファイル内の参照）だけです")
			return
		}
		c.addReference(match[1])
	case valueReference:
		match := referencePattern.FindStringSubmatch(value)
		if match == nil {
			c.add("属性 " + name + " の値 " + quote(value) + " は使えません。使えるのは none か url(#id)（同じファイル内の参照）だけです")
			return
		}
		c.addReference(match[1])
	case valueTransform:
		if !transformPattern.MatchString(value) {
			c.add("属性 " + name + " の値 " + quote(value) + " は使えません。matrix / translate / scale / rotate / skewX / skewY と数字だけにしてください")
		}
	default:
		if !plainValuePattern.MatchString(value) {
			c.add("属性 " + name + " の値 " + quote(value) + " に、使えない文字があります（括弧・引用符・: ; ! \\ など）。関数や url() が書けるのは、fill・stroke・stop-color・clip-path・mask・transform・gradientTransform だけです")
		}
	}
}

func (c *svgCheck) addReference(id string) {
	if id != "" {
		c.refs = append(c.refs, id)
	}
}

func quote(s string) string { return `"` + shorten(s) + `"` }

func (c *svgCheck) resolveReferences() {
	for _, ref := range c.refs {
		if _, ok := c.ids[ref]; !ok {
			c.add("参照先 #" + shorten(ref) + " が、ファイルの中にありません。参照を消すか、参照先を足してください")
		}
	}
}

// urlPattern は、診断に混ざりうる URL（https://… や //host/…）を見つける。
var urlPattern = regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.-]*:)?//[^\s"'<>)）]+`)

// redactURLs は、文字列の中の URL を伏せる。公開の URL を診断やログに残さないため。
func redactURLs(s string) string {
	return urlPattern.ReplaceAllString(s, "（URL）")
}

// shorten は、診断に載せる値を短くする。制御文字は空白にし、URL は伏せる。
func shorten(s string) string {
	const limit = 40
	runes := []rune(strings.Map(func(r rune) rune {
		if r < ' ' {
			return ' '
		}
		return r
	}, redactURLs(s)))
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return string(runes)
}
