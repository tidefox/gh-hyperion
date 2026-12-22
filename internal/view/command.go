package view

// Command is a shell command line a lane ran, as much of it as says what it was for.
type Command struct {
	Work    string   // one of the Work kinds; the project's verify command is not told apart here
	Commits bool     // it runs git commit
	Parts   []string // its simple commands, without quoted text and what stands before a name

	line string
}

// ParseCommand reads a command line.
func ParseCommand(line string) Command {
	return Command{Work: workOf("Bash", line, false), Commits: runsCommit(line), Parts: commandParts(line), line: line}
}

// Verifies says whether the command runs the whole of the project's verify command.
func (c Command) Verifies(verify string) bool { return RunsVerify(c.line, verify) }
