package migrations

// timeoutSettings is the lock_timeout in effect: a session value and, inside a transaction, an optional SET LOCAL one.
type timeoutSettings struct {
	session  string
	local    string
	hasLocal bool
}

type timeoutSavepoint struct {
	name     string
	settings timeoutSettings
}

type timeoutTransaction struct {
	initial    timeoutSettings
	savepoints []timeoutSavepoint
}

func applyTimeoutSetting(settings timeoutSettings, operation *migrationOperation) timeoutSettings {
	setting := operation.LockTimeout
	if setting == nil {
		return settings
	}
	switch setting.Scope {
	case "local":
		if operation.InTransaction {
			return timeoutSettings{session: settings.session, local: setting.Value, hasLocal: true}
		}
		return settings
	case "session":
		return timeoutSettings{session: setting.Value}
	}
	// Both interpretations must agree before a setting with unknown scope establishes protection.
	session := "unknown"
	if settings.session == setting.Value {
		session = settings.session
	}
	if operation.InTransaction {
		return timeoutSettings{session: session, local: setting.Value, hasLocal: true}
	}
	return timeoutSettings{session: session}
}

func applyTimeoutSavepoint(transaction *timeoutTransaction, settings timeoutSettings, operation *migrationOperation) timeoutSettings {
	if !operation.SavepointName.truthy() || !operation.SavepointAction.truthy() {
		return settings
	}
	name := operation.SavepointName.value
	if operation.SavepointAction.is("create") {
		transaction.savepoints = append(transaction.savepoints, timeoutSavepoint{name: name, settings: settings})
		return settings
	}
	position := -1
	for index := len(transaction.savepoints) - 1; index >= 0; index-- {
		if transaction.savepoints[index].name == name {
			position = index
			break
		}
	}
	if position < 0 {
		return settings
	}
	saved := transaction.savepoints[position].settings
	if operation.SavepointAction.is("release") {
		transaction.savepoints = transaction.savepoints[:position]
	} else {
		transaction.savepoints = transaction.savepoints[:position+1]
	}
	if operation.SavepointAction.is("rollback") {
		return saved
	}
	return settings
}

// Only the first lock that can queue on an existing table is reported per file.
func firstLockWithoutTimeout(operations []*migrationOperation) *migrationOperation {
	settings := timeoutSettings{session: "unknown"}
	var transaction *timeoutTransaction
	var activeCallback number
	for _, operation := range operations {
		connection := transactionConnection(operation)
		if !connection.same(activeCallback) {
			// A separate callback may check out a different connection.
			settings = timeoutSettings{session: "unknown"}
			transaction = nil
			activeCallback = connection
		}
		if operation.Kind == "transaction-end" || !operation.InTransaction {
			if operation.TransactionRollback && transaction != nil {
				settings = transaction.initial
			} else {
				settings = timeoutSettings{session: settings.session}
			}
			transaction = nil
		}
		if operation.InTransaction && transaction == nil {
			transaction = &timeoutTransaction{initial: settings}
		}
		if transaction != nil {
			settings = applyTimeoutSavepoint(transaction, settings, operation)
		}
		settings = applyTimeoutSetting(settings, operation)
		effective := settings.session
		if settings.hasLocal {
			effective = settings.local
		}
		if effective == "enabled" || !lockTakingKinds[operation.Kind] || operation.Concurrent || operation.PostgresLockNowait || operation.allowsQueries {
			continue
		}
		if holdsRows(operation) || isDropOfUnknownIndex(operation) {
			return operation
		}
	}
	return nil
}
