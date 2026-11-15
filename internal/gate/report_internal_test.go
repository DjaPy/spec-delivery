package gate

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSameEntryReason(t *testing.T) {
	const base = "- время: today\n- проверки fast: failed\n"
	tests := []struct {
		name string
		got  string
		want string
		same bool
	}{
		{name: "метка изменилась", got: "- отклонение: причина\n", want: "- причина: причина\n", same: true},
		{name: "другая причина", got: "- отклонение: первая\n", want: "- причина: вторая\n"},
		{name: "причина опущена", got: "- отклонение: причина\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.same, sameEntry(base+tt.got, base+tt.want, true))
		})
	}
}
