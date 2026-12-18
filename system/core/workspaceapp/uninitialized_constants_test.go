package workspaceapp

import (
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"app.modules/core/repository"
)

// fillConstants は、bool 以外の全項目に非ゼロの値を入れた定数を返す。
func fillConstants(t *testing.T) repository.ConstantsConfigDoc {
	t.Helper()
	var constants repository.ConstantsConfigDoc
	v := reflect.ValueOf(&constants).Elem()
	for i := range v.NumField() {
		field := v.Field(i)
		switch field.Kind() {
		case reflect.Int:
			field.SetInt(1)
		case reflect.Float32, reflect.Float64:
			field.SetFloat(1)
		case reflect.String:
			field.SetString("x")
		case reflect.Bool:
		case reflect.Struct:
			field.Set(reflect.ValueOf(time.Unix(1, 0)))
		default:
			t.Fatalf("unsupported constants field kind %s: update fillConstants", field.Kind())
		}
	}
	return constants
}

// 人への確認なしで起動するときは、bool 以外が全て設定されていれば未設定の項目なしとみなす（false は正しい設定値でもあるため）。
func TestUninitializedConstantFieldsIgnoringBool(t *testing.T) {
	constants := fillConstants(t)

	assert.Empty(t, uninitializedConstantFields(constants, true))
}

// 対話の起動では従来どおり bool も含めて、値がゼロの項目を「項目名 = 値」で列挙する。
func TestUninitializedConstantFieldsListsZeroFields(t *testing.T) {
	constants := fillConstants(t)
	constants.MaxSeats = 0
	constants.BotConfigSpreadsheetID = ""

	assert.Equal(t,
		[]string{
			"MaxSeats = 0",
			"BotConfigSpreadsheetID = ",
			"YoutubeMembershipEnabled = false",
			"FixedMaxSeatsEnabled = false",
		},
		uninitializedConstantFields(constants, false))
	assert.Equal(t,
		[]string{"MaxSeats = 0", "BotConfigSpreadsheetID = "},
		uninitializedConstantFields(constants, true))
}
