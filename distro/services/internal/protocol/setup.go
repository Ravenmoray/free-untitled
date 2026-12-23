package protocol

// SetupStep is one step of the setup assistant, as data.  The console's
// assistant ('ut setup') and the desktop's follow the same steps, so
// they ask the same questions and run the same commands, which any
// script or the AI agent can run too.
type SetupStep struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Explain string `json:"explain"`
	// Ask, when set, is a yes-or-no question asked first; no skips the
	// step.  AskDefault is the answer if the person just presses Return.
	Ask        string `json:"ask,omitempty"`
	AskDefault bool   `json:"ask_default,omitempty"`
	// Command runs with the fields' values; then each command in Then,
	// with the same values.
	Command string       `json:"command"`
	Then    []string     `json:"then,omitempty"`
	Fields  []SetupField `json:"fields,omitempty"`
	// Current describes the setting as it is, when that's worth saying.
	Current string `json:"current,omitempty"`
	// Pause, when set, is shown after the command succeeds, and the
	// assistant waits for the person to go on: to write down a recovery
	// key, say.
	Pause string `json:"pause,omitempty"`
	// TypeBack names a recovery key in the command's data, such as
	// recovery_key.  Once Pause is shown, the person types the key's
	// last two groups to go on, which checks they've written it down:
	// read as recovery keys are, in any case, with or without the dash,
	// O as 0 and I or L as 1.  After a wrong answer the key is shown
	// again; after three, the assistant says how to make a new one later
	// and goes on.
	TypeBack string `json:"type_back,omitempty"`
}

// SetupField is one of a step's command's arguments.
type SetupField struct {
	Arg string `json:"arg"`
	// Prompt asks the person for the value.  A field without one takes
	// Value, or From.
	Prompt string `json:"prompt,omitempty"`
	Value  string `json:"value,omitempty"`
	// From takes the answer to an earlier step's field, as step.arg,
	// such as account.name.  If that step was skipped, so is this one.
	From    string `json:"from,omitempty"`
	Default string `json:"default,omitempty"`
	// Choices is a query that lists what to choose from: its data is a
	// list of objects with a label, and the value under ChoiceKey.  With
	// Search, the person first types words to look for, which the query
	// takes as its first positional argument.
	Choices   string `json:"choices,omitempty"`
	ChoiceKey string `json:"choice_key,omitempty"`
	Search    bool   `json:"search,omitempty"`
	// Suggest is a query whose text is the default, given this step's
	// answer to SuggestFrom as the argument of the same name.
	Suggest     string `json:"suggest,omitempty"`
	SuggestFrom string `json:"suggest_from,omitempty"`
	// Secret values are typed without being shown, Twice ones twice.
	Secret bool `json:"secret,omitempty"`
	Twice  bool `json:"twice,omitempty"`
	// Optional fields may be left empty, and are then left out.
	Optional bool `json:"optional,omitempty"`
}
