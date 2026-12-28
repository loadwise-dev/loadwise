package system

import "time"

func timeFromMilliseconds(milliseconds int64) time.Time {
	return time.UnixMilli(milliseconds)
}
