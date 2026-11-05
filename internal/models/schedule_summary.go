package models

// ScheduleLateStartSeconds is the start drift above which a scheduled run counts as a late start. One definition, read by the server;
// the dashboard shows the count the server sends (RFC-009 §25).
const ScheduleLateStartSeconds = 30

// ScheduleRunSummary is the server's roll-up of a schedule's recent runs: how they ended and how late they started.
type ScheduleRunSummary struct {
	Total                 int     `json:"total"`
	Ok                    int     `json:"ok"`
	Failed                int     `json:"failed"`
	Other                 int     `json:"other"`
	LateStarts            int     `json:"late_starts"`
	WorstStartDriftSecond float64 `json:"worst_start_drift_seconds"`
	LateStartThreshold    int     `json:"late_start_threshold_seconds"` // so the dashboard can say what "late" means without a copy of the number
}

// SummarizeScheduleRuns folds (status, start drift) pairs into a ScheduleRunSummary. A nil drift means the run has not started, which is
// not the same as on time, so it is never a late start. "Completed" is the stored success status ("Succeeded" is accepted too).
func SummarizeScheduleRuns(statuses []string, startDrifts []*float64) ScheduleRunSummary {
	s := ScheduleRunSummary{Total: len(statuses), LateStartThreshold: ScheduleLateStartSeconds}
	for i, st := range statuses {
		switch st {
		case "Completed", "Succeeded":
			s.Ok++
		case "Failed":
			s.Failed++
		default:
			s.Other++
		}
		if i < len(startDrifts) && startDrifts[i] != nil {
			d := *startDrifts[i]
			if d > ScheduleLateStartSeconds {
				s.LateStarts++
			}
			if d > s.WorstStartDriftSecond {
				s.WorstStartDriftSecond = d
			}
		}
	}
	return s
}
