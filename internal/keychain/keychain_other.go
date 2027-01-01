//go:build !darwin

package keychain

func platformStore() Store { return unsupported{} }
