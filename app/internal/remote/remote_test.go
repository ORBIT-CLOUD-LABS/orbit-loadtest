package remote

import "testing"

func TestMuxBroken(t *testing.T) {
	cases := map[string]bool{
		"mux_client_request_session: read from master failed: Broken pipe":                      true,
		"ControlSocket /Users/x/.ssh/orbit-loadtest-abc already exists, disabling multiplexing": true,
		"Control socket connect(/Users/x/.ssh/orbit-loadtest-abc): Connection refused":          true,
		"orbit@io.orbit-labs.space: Permission denied (publickey,password).":                    false,
		"ssh: connect to host io.orbit-labs.space port 22: Operation timed out":                 false,
	}
	for in, want := range cases {
		if got := muxBroken(in); got != want {
			t.Errorf("muxBroken(%q) = %v, want %v", in, got, want)
		}
	}
}
