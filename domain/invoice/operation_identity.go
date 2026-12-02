package invoice

import "strings"

type OperationIdentity struct {
	Strategy string
	Aliases  map[string]string
}

func (r OperationIdentity) BankKey(channel, operationID string) string {
	if channel == "manual" {
		operationID = strings.TrimSpace(operationID)
	}
	if operationID == "" {
		return ""
	}
	var canonical string
	switch r.Strategy {
	case "shared_operation_id":
		canonical = operationID
	case "mapped_operation_id":
		if channel == "" {
			channel = "webhook"
		}
		canonical = r.Aliases[channel+":"+operationID]
	}
	if canonical == "" {
		return ""
	}
	return "bank:" + canonical
}
