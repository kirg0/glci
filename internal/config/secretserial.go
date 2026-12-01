package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const SecretsSerialFileName = "secrets.serial"

const maxSerialFileSize = 32

var ErrSecretsSerial = errors.New("the last known serial of secrets.enc is unreadable")

func SecretsSerialPath(root string) string {
	return filepath.Join(root, DefaultDir, SecretsSerialFileName)
}

func ReadSecretsSerial(root string) (uint64, error) {
	path := SecretsSerialPath(root)
	broken := func(reason string) error {
		return fmt.Errorf("%w: %s %s: delete it to forget the last known serial", ErrSecretsSerial, path, reason)
	}

	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, broken("cannot be opened: " + err.Error())
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxSerialFileSize))
	if err != nil {
		return 0, broken("cannot be read: " + err.Error())
	}
	text, ok := strings.CutSuffix(string(data), "\n")
	n, perr := strconv.ParseUint(text, 10, 64)
	if !ok || perr != nil {
		return 0, broken("does not hold a decimal serial and a newline")
	}

	return n, nil
}

func WriteSecretsSerial(root string, serial uint64) error {
	return WriteOwnerOnly(SecretsSerialPath(root), []byte(strconv.FormatUint(serial, 10)+"\n"))
}
