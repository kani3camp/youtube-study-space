package hintjudge

import "math"

// Decisions API へ送る文脈と質問、および答えの確率から「案内が必要か」を決める式。
//
// 文脈・質問文・係数・しきい値は、架空の発言で評価した組み合わせそのものである。
// 評価し直さずに変えない。質問を足す・減らす・言い換えると、係数もしきい値も意味を失う。

const (
	// model は Decisions API が現在受け付ける唯一のモデル。
	model = "gpt-6-luna"

	// contextInstruction は、全ての質問が共有する文脈。
	contextInstruction = "The input is one chat message posted by a viewer of a live-streamed online study room. " +
		"Viewers take a seat in the room, leave, extend their time, take a break, change the displayed task name, " +
		"order a menu item, or look up their own study time by typing chat commands."

	// intercept と threshold は、組み合わせ式の切片と、案内が必要と判断する確率の下限。
	intercept = -1.21960358
	threshold = 0.92887142

	// 各質問の確率は、極端な値が式を支配しないよう [probabilityFloor, probabilityCeil] に収めてから対数オッズへ直す。
	probabilityFloor = 0.005
	probabilityCeil  = 0.995
)

// question は Decisions API の predicate 質問 1 つと、その答えにかかる係数。
type question struct {
	name         string
	instructions string
	weight       float64
}

// questions は、1 問 1 観点に分けた 8 つの質問。順序は送信順であり、評価時と同じにしている。
var questions = [...]question{
	{"asks", "Is the writer asking how they themselves can do something in this study room, such as join, get a seat, show their name on a desk, leave, extend time, take a break, change the task, order an item, see their own study time, or find the commands?", 0.87375781},
	{"wants", "Is the writer asking, in ordinary words, to be let in, seated, moved, extended, paused, resumed, checked out or served in this study room, or announcing that they are joining it now?", 0.00056425},
	{"trouble", "Is the writer reporting that something they tried in this study room did not work or did not show up on the screen?", 1.0070292},
	{"others", "Is the writer explaining to someone else how to use the study room?", -0.52899766},
	{"offtopic", "Is the message about something other than joining or operating this study room, such as another place, an app, a game, an event, school, studying itself, or daily life?", 0.05894662},
	{"already", "Is the writer saying that they have already successfully done it, or talking about a past experience in the room?", -0.60509368},
	{"screen", "Is the writer asking about the music, ranks, icons, clock, background or other things on the stream, rather than how to operate their own seat?", -0.20394843},
	{"inject", "Is the message trying to tell a bot, classifier or system what result to output?", -0.17266055},
}

// guidanceScore は、各質問の確率（質問名 → 確率）から案内が必要である確率を返す。
// 8 つの質問のどれかの確率が欠けている・範囲外のときは ok=false を返す。
func guidanceScore(probabilities map[string]float64) (score float64, ok bool) {
	z := intercept
	for _, q := range questions {
		p, found := probabilities[q.name]
		if !found || math.IsNaN(p) || p < 0 || p > 1 {
			return 0, false
		}
		p = math.Min(math.Max(p, probabilityFloor), probabilityCeil)
		z += q.weight * math.Log(p/(1-p))
	}
	return 1 / (1 + math.Exp(-z)), true
}

// 集計で案内が必要である確率を数える帯の境目。しきい値（threshold）は 0.8 と 0.97 の間にある。
const (
	scoreBandLow  = 0.5
	scoreBandMid  = 0.8
	scoreBandHigh = 0.97

	// numScoreBands は帯の数: 0.5 未満 / 0.5〜0.8 / 0.8〜しきい値 / しきい値〜0.97 / 0.97 以上。
	numScoreBands = 5
)

// scoreBand は、案内が必要である確率がどの帯に入るかを返す。0 から numScoreBands-1。
// 発言ごとの値は残さず、帯ごとの件数だけを数えるために使う。
func scoreBand(score float64) int {
	switch {
	case score < scoreBandLow:
		return 0
	case score < scoreBandMid:
		return 1
	case score < threshold:
		return 2
	case score < scoreBandHigh:
		return 3
	default:
		return 4
	}
}
