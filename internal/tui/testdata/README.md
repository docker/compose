# Fixtures for the awkward cases

Used by `tapes/cases.tape` against a real engine (the unit tests use the in-memory fake).

* `broken/`: a compose file that does not parse. The TUI opens on the project list with the project marked "invalid file".
* `oneshot/`: a run-to-completion service (`init`, target of `service_completed_successfully`) and a service that exits 3.
* `build/`: a service that must be built before `up`, and one whose image cannot be pulled (the failure is shown in full).
