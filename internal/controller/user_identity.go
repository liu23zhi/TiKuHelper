package controller

import "github.com/itihey/tikuAdapter/internal/extensionlogs"

func receiptRowUserIDs(rows []extensionlogs.DiagnosticReceiptRow) []int32 {
	ids := make([]int32, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.UserID)
	}
	return ids
}

func recordUserIDs(rows []extensionlogs.Record) []int32 {
	ids := make([]int32, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.UserID)
	}
	return ids
}
