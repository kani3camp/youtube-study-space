package workspaceapp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"app.modules/core/i18n"
	i18nmsg "app.modules/core/i18n/typed"
	"app.modules/core/repository"
	"app.modules/core/utils"
)

// 時間を0分と指定したコマンドは、範囲外と同じ案内で断る。省略した場合とは区別する。
func TestValidateDuration_ZeroMinutesIsRejectedAsOutOfRange(t *testing.T) {
	require.NoError(t, i18n.LoadLocaleFolderFS())
	app := WorkspaceApp{
		Configs: &Configs{
			Constants: repository.ConstantsConfigDoc{
				MinWorkTimeMin:      5,
				MaxWorkTimeMin:      300,
				MinBreakDurationMin: 5,
				MaxBreakDurationMin: 60,
			},
		},
	}
	workRange := i18nmsg.ValidateInvalidWorkTimeRange(5, 300)
	breakRange := i18nmsg.ValidateInvalidBreakTimeRange(5, 60)

	t.Run("入室", func(t *testing.T) {
		tests := []struct {
			name    string
			message string
			want    string
		}{
			{"min 0", "!in min 0", workRange},
			{"作業名のあとの min 0", "!in 数学 min 0", workRange},
			{"席番号つきの min 0", "!in 12 min 0", workRange},
			{"メンバー席への min 0", "/in min 0", workRange},
			{"範囲の下限未満", "!in min 4", workRange},
			{"範囲の下限", "!in min 5", ""},
			{"省略", "!in", ""},
			{"作業名だけ", "!in 数学", ""},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				command, parseMessage := utils.ParseCommand(tt.message, tt.message[0] == '/')
				require.Empty(t, parseMessage)
				require.NotNil(t, command)
				assert.Equal(t, tt.want, app.ValidateCommand(*command))
			})
		}
	})

	t.Run("!more", func(t *testing.T) {
		for _, message := range []string{"!more 0", "!more min 0"} {
			command, parseMessage := utils.ParseCommand(message, false)
			require.Empty(t, parseMessage, message)
			assert.Equal(t, i18nmsg.ValidateNonOneOrMoreExtendedTime(), app.ValidateCommand(*command), message)
		}
		command, parseMessage := utils.ParseCommand("!more", false)
		require.Empty(t, parseMessage)
		assert.Empty(t, app.ValidateCommand(*command), "省略はそのまま")
	})

	t.Run("!break", func(t *testing.T) {
		for _, message := range []string{"!break 0", "!break min 0"} {
			command, parseMessage := utils.ParseCommand(message, false)
			require.Empty(t, parseMessage, message)
			assert.Equal(t, breakRange, app.ValidateCommand(*command), message)
		}
		command, parseMessage := utils.ParseCommand("!break", false)
		require.Empty(t, parseMessage)
		assert.Empty(t, app.ValidateCommand(*command), "省略はそのまま")
	})

	t.Run("!change", func(t *testing.T) {
		for _, tt := range []struct {
			state repository.SeatState
			want  string
		}{
			{repository.WorkState, workRange},
			{repository.BreakState, breakRange},
		} {
			command, parseMessage := utils.ParseCommand("!change min 0", false)
			require.Empty(t, parseMessage)
			err := app.ValidateChange(command.ChangeOption, tt.state)
			require.Error(t, err)
			assert.Equal(t, tt.want, err.Error())
		}
		command, parseMessage := utils.ParseCommand("!change 数学", false)
		require.Empty(t, parseMessage)
		assert.NoError(t, app.ValidateChange(command.ChangeOption, repository.WorkState), "時間を書かない変更はそのまま")
	})
}
