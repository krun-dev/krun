package storage

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var migrationSQLToken = regexp.MustCompile(`(?is)^(?:--[^\r\n]*|/\*|'(?:[^']|'')*'|"(?:[^"]|"")*"|[a-z_][a-z_0-9$]*|[[:space:]]+|.)`)

// Check incremental SQL before execution. The initial schema is used only for
// an empty database and declares the routines and triggers the application uses.
func validateMigrationSQL(sql string) error {
	statementStart := true
	for sql != "" {
		token := migrationSQLToken.FindString(sql)
		sql = sql[len(token):]
		switch {
		case token == "/*":
			var err error
			sql, err = skipMigrationComment(sql)
			if err != nil {
				return err
			}
			continue
		case strings.HasPrefix(token, "--") || strings.TrimSpace(token) == "":
			continue
		case token == ";":
			statementStart = true
			continue
		case strings.Contains(token, "\\") || token == "$" || token == "'" || token == "\"":
			return errors.New("migration contains unsupported quoting or executable SQL")
		}

		word := strings.ToUpper(token)
		switch word {
		case "DELETE", "DROP", "TRUNCATE":
			return fmt.Errorf("%s must be executed separately by a database operator", word)
		case "CALL", "EXECUTE", "EXTENSION", "FUNCTION", "PROCEDURE", "RULE", "TRIGGER":
			return fmt.Errorf("migration contains unsupported SQL keyword %s", word)
		}
		if statementStart {
			switch word {
			case "ALTER", "COMMENT", "CREATE", "INSERT", "UPDATE":
				statementStart = false
			default:
				return fmt.Errorf("migration contains unsupported statement %q", word)
			}
		}
	}
	return nil
}

func skipMigrationComment(sql string) (string, error) {
	depth := 1
	for i := 0; i+1 < len(sql); i++ {
		switch sql[i : i+2] {
		case "/*":
			depth++
			i++
		case "*/":
			depth--
			if depth == 0 {
				return sql[i+2:], nil
			}
			i++
		}
	}
	return "", errors.New("migration has an unterminated block comment")
}
