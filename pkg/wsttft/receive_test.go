package wsttft

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWSTTFTExtract(t *testing.T) {
	field := Field("0123456789abcdef0123456789abcdef")
	const wire = `{"type":"response.output_text.delta","delta":"字","_kkai_ttft_ms_3eb1bd439947eb762998e566":126}`
	body, ms := Extract([]byte(wire), field)
	require.NotNil(t, ms)
	require.EqualValues(t, 126, *ms)
	require.Equal(t, `{"type":"response.output_text.delta","delta":"字"}`, string(body))
	body, ms = Extract([]byte(wire), Field("another-connection"))
	require.Nil(t, ms)
	require.Equal(t, wire, string(body))
	for _, v := range []string{"null", "true", "-42", "0", "1.5", "1e3", `"5"`, "9223372036854775808", "{}"} {
		frame := fmt.Sprintf(`{"type":"response.output_text.delta","%s":%s,"delta":"ok"}`, field, v)
		body, ms := Extract([]byte(frame), field)
		require.Nil(t, ms, v)
		require.Equal(t, `{"type":"response.output_text.delta","delta":"ok"}`, string(body))
	}
	raw := fmt.Sprintf(`{"item":{"%s":12},"delta":"%s"}`, field, field)
	body, ms = Extract([]byte(raw), field)
	require.Nil(t, ms)
	require.Equal(t, raw, string(body))
}
