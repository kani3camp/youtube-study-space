package replylang

import (
	_ "embed"
	"strings"
	"testing"
)

// samplesTSV は、発言の見本。すべて作ったもので、利用者の発言ではない。
// 「判定」は Detect の結果で、書いた人の言語と違う行は、分かったうえで許している取り違えと見落とし。
//
//go:embed testdata/samples.tsv
var samplesTSV string

type sample struct {
	message, workName string
	writer, want      Language
}

func loadSamples(t *testing.T) []sample {
	t.Helper()
	var samples []sample
	for _, line := range strings.Split(strings.TrimSpace(samplesTSV), "\n")[1:] {
		f := strings.Split(line, "\t")
		if len(f) != 5 {
			t.Fatalf("列の数が違う: %q", line)
		}
		samples = append(samples, sample{message: f[0], workName: f[1], writer: Language(f[2]), want: Language(f[3])})
	}
	return samples
}

// 許している取り違えと見落としのほかに、書いた人と違う言語と判定する見本がない。
// 許す行を増やすときは、下の件数も変える。日本語の見本を中国語とする行は、旧字体の「數學」だけの1件に限る。
func TestDetect_SamplesDoNotGetWorse(t *testing.T) {
	type mistake struct{ writer, got Language }
	known := map[mistake]int{}
	samples := loadSamples(t)
	for _, s := range samples {
		if s.want != s.writer {
			known[mistake{s.writer, s.want}]++
		}
		if got := Detect(s.workName); got != s.writer && got != s.want {
			t.Errorf("Detect(%q) = %s、書いた人は %s", s.workName, got, s.writer)
		}
	}

	if len(samples) != 317 {
		t.Errorf("見本が %d 件", len(samples))
	}
	for m, want := range map[mistake]int{
		{Japanese, TraditionalChinese}: 1,
		{Japanese, Korean}:             2,
		{TraditionalChinese, Japanese}: 41,
		{TraditionalChinese, Korean}:   0,
		{Korean, Japanese}:             1,
		{Korean, TraditionalChinese}:   0,
	} {
		if known[m] > want {
			t.Errorf("%s を %s とする見本が %d 件、許すのは %d 件", m.writer, m.got, known[m], want)
		}
	}
}

// 作業名を取り出せない書き方の誤りでは、発言の全文で判定する。コマンドやオプションが付いていても、作業名だけのときと結果は同じ。
func TestDetect_WholeMessageAgreesWithWorkName(t *testing.T) {
	for _, s := range loadSamples(t) {
		if s.workName == "" {
			continue
		}
		if whole, name := Detect(s.message), Detect(s.workName); whole != name {
			t.Errorf("%q: 全文 %s、作業名 %s", s.message, whole, name)
		}
	}
}
