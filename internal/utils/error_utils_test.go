package utils

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

type apiError struct {
	status string
	body   string
}

func (e apiError) Error() string { return e.status }
func (e apiError) Body() []byte  { return []byte(e.body) }

const (
	deleteReply  = `{"status": "failed", "message": "Object(s) could not be deleted as they are predefined objects:</br>packet_queue|(Packet Queue)|"}`
	putReply     = `{"Error":"Failed to decrypt some encrypted fields."}`
	payloadReply = `{"payload":"something went wrong"}`
)

func TestAPIErrorMessageReadsEveryReplyShape(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"DELETE message": {deleteReply, "Object(s) could not be deleted as they are predefined objects:\npacket_queue|(Packet Queue)|"},
		"PUT Error":      {putReply, "Failed to decrypt some encrypted fields."},
		"payload":        {payloadReply, "something went wrong"},
		"no reason":      {`{"status":"failed"}`, ""},
		"not JSON":       {`<html>bad gateway</html>`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := APIErrorMessage(apiError{"400 Bad Request", tc.body}); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
	if got := APIErrorMessage(errors.New("plain")); got != "" {
		t.Fatalf("an error without a body gave %q", got)
	}
}

func TestFormatOpenAPIErrorShowsTheReason(t *testing.T) {
	diags := FormatOpenAPIError(apiError{"400 Bad Request", putReply}, "Failed to create switchpoint leaf1")
	if !diags.HasError() {
		t.Fatal("expected an error")
	}
	if detail := diags[0].Detail(); !strings.Contains(detail, "Failed to decrypt some encrypted fields.") || !strings.Contains(detail, "400 Bad Request") {
		t.Fatalf("detail does not carry the status and the API reason: %q", detail)
	}
}

func TestFormatOpenAPIErrorTruncatesLongReasons(t *testing.T) {
	var lines []string
	for i := 0; i < 50; i++ {
		lines = append(lines, "threshold|T| could not be deleted as it was referenced by threshold_group|G|")
	}
	body := `{"message": "Object(s) could not be deleted as they are referenced by other objects:</br>` + strings.Join(lines, "</br>") + `"}`
	detail := FormatOpenAPIError(apiError{"400 Bad Request", body}, "Failed to delete threshold T")[0].Detail()
	if !strings.Contains(detail, "… and 31 more lines") {
		t.Fatalf("long reason was not truncated as expected: %q", detail[len(detail)-80:])
	}
}

type statusError struct {
	apiError
	code int
}

func (e statusError) HTTPStatusCode() int { return e.code }

func diagnosticText(t *testing.T, err error) (string, string) {
	t.Helper()
	diagnostics := FormatOpenAPIError(err, "Failed to delete eth_port_profile DC_TC_404")
	if len(diagnostics) != 1 {
		t.Fatalf("got %d diagnostics, want 1", len(diagnostics))
	}
	return diagnostics[0].Summary(), diagnostics[0].Detail()
}

func TestA404InTheReasonIsNotAnUnsupportedResource(t *testing.T) {
	reason := `{"status": "failed", "message": "Object(s) could not be deleted as they are referenced by other objects:</br>eth_port_profile|DC_TC_404| could not be deleted as it was referenced by bundle|~10G Port_indentured_10GRack-1-81-7691_40420_0|"}`
	for name, err := range map[string]error{
		"OpenAPI error":             apiError{"400 Bad Request", reason},
		"collection error with 400": statusError{apiError{"error reading verity_eth_port_profile: unexpected status 400 Bad Request", reason}, 400},
		"partial-delete error":      errors.New(`eth_port_profile "DC_TC_404" could not be deleted: eth_port_profile|DC_TC_404| could not be deleted as it was referenced by bundle|~10G Port_indentured_10GRack-1-81-7691_40420_0|`),
	} {
		t.Run(name, func(t *testing.T) {
			summary, detail := diagnosticText(t, err)
			if summary == "Unsupported Resource Type" || strings.Contains(detail, "not supported") {
				t.Fatalf("summary %q, detail %q: a 404 in a name must not read as unsupported", summary, detail)
			}
			if !strings.Contains(detail, "eth_port_profile|DC_TC_404| could not be deleted") || !strings.Contains(detail, "_40420_0") {
				t.Fatalf("detail %q, want the API's reason", detail)
			}
		})
	}
}

func TestA404KeepsItsStatusAndTheAPIReason(t *testing.T) {
	for name, err := range map[string]error{
		"collection read":         statusError{apiError{"error reading verity_eth_port_profile: unexpected status 404 Not Found", `{"message": "route not found"}`}, 404},
		"wrapped collection read": fmt.Errorf("fetching: %w", statusError{apiError{"error reading verity_eth_port_profile: unexpected status 404 Not Found", `{"message": "route not found"}`}, 404}),
		"other request":           statusError{apiError{"404 Not Found", `{"message": "route not found"}`}, 404},
	} {
		t.Run(name, func(t *testing.T) {
			summary, detail := diagnosticText(t, err)
			if summary == "Unsupported Resource Type" || !strings.Contains(detail, "404 Not Found") || !strings.Contains(detail, "route not found") {
				t.Fatalf("summary %q, detail %q: want the status and the API's reason", summary, detail)
			}
		})
	}
}

func TestATransportErrorIsShownAsIs(t *testing.T) {
	summary, detail := diagnosticText(t, errors.New("error reading verity_eth_port_profile: dial tcp: connection refused"))
	if summary == "Unsupported Resource Type" || !strings.Contains(detail, "connection refused") {
		t.Fatalf("summary %q, detail %q: want the transport error", summary, detail)
	}
}

func TestHTTPStatusCodeAndBodySurviveWrapping(t *testing.T) {
	err := fmt.Errorf("outer: %w", statusError{apiError{"400 Bad Request", `{"message": "rejected"}`}, 400})
	if code, ok := HTTPStatusCode(err); !ok || code != 400 {
		t.Fatalf("HTTPStatusCode = %d, %v; want 400, true", code, ok)
	}
	if got := APIErrorMessage(err); got != "rejected" {
		t.Fatalf("APIErrorMessage = %q, want the reason through the wrapper", got)
	}
	if _, ok := HTTPStatusCode(apiError{"400 Bad Request", "{}"}); ok {
		t.Fatal("an error without a structured status must not report one")
	}
}
