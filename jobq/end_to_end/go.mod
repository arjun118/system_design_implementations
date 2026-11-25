module jobq-end-to-end

go 1.26.1

require (
	arjun118.github.io/jobq-go v0.0.0
	github.com/rs/zerolog v1.35.1
)

require (
	github.com/google/uuid v1.6.0 // indirect
	github.com/mattn/go-colorable v0.1.14 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	golang.org/x/sys v0.29.0 // indirect
)

replace arjun118.github.io/jobq-go => ../src/sdk/go
