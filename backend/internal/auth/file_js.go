package auth

import "os"

func openCredential(string) (*os.File, error) { return nil, os.ErrPermission }
