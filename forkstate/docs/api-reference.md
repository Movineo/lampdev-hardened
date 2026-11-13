# Go API reference

The supported package is `github.com/Movineo/forkstate`. Applications do not
need to import `internal` packages.

```go
project, err := forkstate.CreateProject("./demo")
if err != nil {
    log.Fatal(err)
}

main, err := project.OpenBranch("main")
if err != nil {
    log.Fatal(err)
}
defer main.Close()

if err := main.Append(forkstate.Event{
    Type: "add",
    Key:  "balance",
    Value: 100,
}); err != nil {
    log.Fatal(err)
}

state, err := main.State()
if err != nil {
    log.Fatal(err)
}
fmt.Println(state["balance"])
```

`Project` supports creation/opening, branch forking, and promotion. `Branch`
supports append, event reads, current and historical state reconstruction,
comparison, history hashing, and close. Durable snapshots are available
through `CreateSnapshot`, `ListSnapshots`, `VerifySnapshot`, and
`ReconstructFromSnapshot`.

Returned states, events, changes, and metadata are copies. Callers may mutate
them without changing the runtime. Branch handles should be closed when no
longer needed. The current API exposes the integer-map reference engine; a
generic application-specific state-machine interface is not yet part of the
stable API.
