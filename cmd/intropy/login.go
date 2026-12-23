package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/integrio-intropy/intropy-cli/internal/config"
	"github.com/integrio-intropy/intropy-cli/internal/registryauth"
	"github.com/spf13/cobra"
)

var loginOpts struct {
	registryURL, provider string
}

var loginCmd = &cobra.Command{
	Use:   "login",
	Short: "Log in to the message registry",
	Long: "Sign in to the message registry at --registry-url or registryUrl, for a registry that requires it. " +
		"Prints a page to open and a code to enter there, on this machine or any other, and waits. The registry says which identity provider to use; when it trusts several, choose one with --provider. " +
		"The token is kept per registry in credentials.json beside the configuration file, readable by you only, sent to that registry alone, and renewed when it expires. " +
		"In CI, set INTROPY_REGISTRY_TOKEN to a token instead; it is used ahead of any login.",
	Args: usageArgs(cobra.NoArgs),
	RunE: func(cmd *cobra.Command, args []string) error {
		url, err := registryURL(loginOpts.registryURL)
		if err != nil {
			return err
		}
		if err := registryauth.CheckSecure(url); err != nil {
			return newUsageErrorf("login: %v", err)
		}
		store, err := registryStore()
		if err != nil {
			return err
		}
		ctx, cancel := commandContext(cmd)
		defer cancel()
		stderr := cmd.ErrOrStderr()

		providers, err := store.Providers(ctx, url)
		if errors.Is(err, registryauth.ErrNoLogin) {
			fmt.Fprintf(stderr, "%s requires no login\n", url)
			return nil
		}
		if err != nil {
			return fmt.Errorf("login: %w", err)
		}
		provider, err := pickProvider(providers, loginOpts.provider)
		if err != nil {
			return err
		}
		fmt.Fprintf(stderr, "logging in to %s with %s (%s)\n", url, registryauth.Printable(provider.Name), registryauth.Printable(provider.Issuer))
		credential, err := store.Login(ctx, provider, func(d registryauth.DeviceCode) {
			fmt.Fprintf(stderr, "open    %s\nenter   %s\n", registryauth.Printable(d.URL), registryauth.Printable(d.UserCode))
		})
		if err != nil {
			return fmt.Errorf("login: %w", err)
		}
		status, err := store.Check(ctx, url, credential)
		if err != nil {
			return fmt.Errorf("login: %w", err)
		}
		if status != http.StatusOK {
			return fmt.Errorf("login: signed in, but %s answered %d %s%s", url, status, http.StatusText(status), loginRefusal(status))
		}
		if err := store.Save(url, credential); err != nil {
			return fmt.Errorf("login: %w", err)
		}
		fmt.Fprintf(stderr, "logged in to %s\n", url)
		if os.Getenv(registryauth.EnvToken) != "" {
			fmt.Fprintf(stderr, "warning: %s is set and is used instead of this login\n", registryauth.EnvToken)
		}
		return nil
	},
}

// loginRefusal explains a registry that refuses a token it was just issued.
func loginRefusal(status int) string {
	if status == http.StatusForbidden {
		return "\nthe account may not read this registry; ask its owner for access"
	}
	return ""
}

// pickProvider chooses where to sign in. Several are never chosen between by
// guess: an account exists in one of them.
func pickProvider(providers []registryauth.Provider, name string) (registryauth.Provider, error) {
	if name == "" && len(providers) == 1 {
		return providers[0], nil
	}
	i := slices.IndexFunc(providers, func(p registryauth.Provider) bool { return p.Name == name })
	if i >= 0 && name != "" {
		return providers[i], nil
	}
	names := make([]string, len(providers))
	for i, p := range providers {
		names[i] = registryauth.Printable(p.Name)
	}
	if name == "" {
		return registryauth.Provider{}, newUsageErrorf("the registry accepts logins from several providers\nchoose one with --provider: %s", strings.Join(names, ", "))
	}
	return registryauth.Provider{}, newUsageErrorf("the registry has no login provider %q\nchoose one with --provider: %s", name, strings.Join(names, ", "))
}

var logoutOpts struct {
	registryURL string
}

var logoutCmd = &cobra.Command{
	Use:   "logout",
	Short: "Forget the message registry login",
	Long: "Remove the stored login for the message registry at --registry-url or registryUrl from this machine. " +
		"The identity provider is not contacted: a token copied elsewhere stays valid until it expires.",
	Args: usageArgs(cobra.NoArgs),
	RunE: func(cmd *cobra.Command, args []string) error {
		url, err := registryURL(logoutOpts.registryURL)
		if err != nil {
			return err
		}
		store, err := registryStore()
		if err != nil {
			return err
		}
		removed, err := store.Delete(url)
		if err != nil {
			return fmt.Errorf("logout: %w", err)
		}
		if removed {
			fmt.Fprintf(cmd.ErrOrStderr(), "logged out of %s\n", url)
		} else {
			fmt.Fprintf(cmd.ErrOrStderr(), "not logged in to %s\n", url)
		}
		return nil
	},
}

func registryStore() (*registryauth.Store, error) {
	dir, err := config.Dir()
	if err != nil {
		return nil, err
	}
	return registryauth.NewStore(dir), nil
}

// registryToken is what the registry clients call before each request.
func registryToken(url string) (func(context.Context) (string, error), error) {
	store, err := registryStore()
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (string, error) { return store.Token(ctx, url) }, nil
}

func init() {
	loginCmd.Flags().StringVar(&loginOpts.registryURL, "registry-url", "", flagUsageRegistryURL)
	loginCmd.Flags().StringVar(&loginOpts.provider, "provider", "", "identity provider to sign in with, when the registry accepts several")
	logoutCmd.Flags().StringVar(&logoutOpts.registryURL, "registry-url", "", flagUsageRegistryURL)
	rootCmd.AddCommand(loginCmd, logoutCmd)
}
