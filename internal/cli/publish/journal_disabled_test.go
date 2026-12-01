package publish

// Journals live under the working directory and would let one test resume
// another's run; this package's tests run without them.
func init() {
	publishJournalRootOverride = publishJournalsDisabled
}
