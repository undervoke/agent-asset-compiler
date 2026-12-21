package message

import _ "embed"

// CursorInjector is an ES module whose inject function delivers messages to an
// agent of the Cursor SDK. The SDK keeps runs inside its own Node process, so
// the worker imports the module there.
//
//go:embed cursor.mjs
var CursorInjector string
