package workspaceapp

import "testing"

func TestNGWordConfig_Count(t *testing.T) {
	cfg := NewNGWordConfig(
		[]string{"a", "b"},
		[]string{"c"},
		[]string{"d", "e", "f"},
		[]string{"g"},
	)

	if got, want := cfg.Count(), 7; got != want {
		t.Fatalf("Count() = %d, want %d", got, want)
	}
}

func TestNewNGWordConfig_ClonesSlices(t *testing.T) {
	blockChat := []string{"before"}
	blockChannel := []string{"before"}
	notificationChat := []string{"before"}
	notificationChannel := []string{"before"}

	cfg := NewNGWordConfig(blockChat, blockChannel, notificationChat, notificationChannel)

	blockChat[0] = "after"
	blockChannel[0] = "after"
	notificationChat[0] = "after"
	notificationChannel[0] = "after"

	if got, want := cfg.blockRegexesForChatMessage[0], "before"; got != want {
		t.Fatalf("blockRegexesForChatMessage[0] = %q, want %q", got, want)
	}
	if got, want := cfg.blockRegexesForChannelName[0], "before"; got != want {
		t.Fatalf("blockRegexesForChannelName[0] = %q, want %q", got, want)
	}
	if got, want := cfg.notificationRegexesForChatMessage[0], "before"; got != want {
		t.Fatalf("notificationRegexesForChatMessage[0] = %q, want %q", got, want)
	}
	if got, want := cfg.notificationRegexesForChannelName[0], "before"; got != want {
		t.Fatalf("notificationRegexesForChannelName[0] = %q, want %q", got, want)
	}
}

func TestNGWordConfig_AllowsWorkName(t *testing.T) {
	cfg := NewNGWordConfig([]string{"あい"}, []string{"漢検"}, []string{"うえ"}, []string{"簿記"})

	for workName, want := range map[string]bool{
		"":         true,
		"漢検と簿記":    true, // チャンネル名用の NG ワードは作業名には使わない
		"あ35分い":    true,
		"あい":       false, // 時間を除いてつながった、ブロック対象の NG ワード
		"うえ":       false, // 通知対象の NG ワード
		"漢検 あいの復習": false,
	} {
		if got := cfg.allowsWorkName(workName); got != want {
			t.Errorf("allowsWorkName(%q) = %v, want %v", workName, got, want)
		}
	}

	broken := NewNGWordConfig(nil, nil, []string{"("}, nil)
	if broken.allowsWorkName("漢検") {
		t.Error("allowsWorkName() = true for an unusable regex, want false")
	}
}
