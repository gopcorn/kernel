package sdk

// Request is one call to one operation of one feature.
type Request struct {
	Feature string
	Op      string
	Key     string // idempotency key; empty when the caller sent none
	Body    []byte // the raw request body
	Caller  Caller
	// Headers holds only the headers the operation listed in Op.Headers,
	// over HTTP. It is nil for calls from other features.
	Headers Headers
}

// Response is what an operation sends back.
type Response struct {
	Status int    // HTTP style number: 200, 400 etc.
	Body   []byte // the raw bytes that the kernel passes along without validation
}
