package system

// ReadProblem says in plain words why a file cannot be read and what to do; "" when err has no known remedy.
func ReadProblem(err error) string {
	switch ErrorCode(err) {
	case "EACCES", "EPERM":
		return "permission denied. Give yourself read access to it and run Loadwise again."
	case "EBUSY":
		return "another program has it open. Close that program and run Loadwise again."
	}
	return ""
}
