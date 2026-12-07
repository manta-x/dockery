package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"api/internal/biz"
	"api/internal/conf"
	"api/internal/embeddedregistry"
	"api/internal/web"

	"github.com/go-kratos/kratos/v2"
	"github.com/go-kratos/kratos/v2/config"
	"github.com/go-kratos/kratos/v2/config/file"
	"github.com/go-kratos/kratos/v2/encoding"
	_ "github.com/go-kratos/kratos/v2/encoding/yaml"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/middleware/tracing"
	"github.com/go-kratos/kratos/v2/transport/http"
	"google.golang.org/protobuf/proto"

	_ "go.uber.org/automaxprocs"
)

// go build -ldflags "-X main.Version=x.y.z"
var (
	Name          string
	Version       string
	flagconf      string
	flagDataDir   string
	flagListen    string
	flagPublicURL string

	id, _ = os.Hostname()
)

type ymlCodec struct{ encoding.Codec }

func (ymlCodec) Name() string { return "yml" }

func init() {
	encoding.RegisterCodec(ymlCodec{Codec: encoding.GetCodec("yaml")})
	flag.StringVar(&flagconf, "conf", "", "YAML file or directory (default ~/.dockery/config.yml)")
	flag.StringVar(&flagDataDir, "data-dir", os.Getenv("DOCKERY_DATA_DIR"), "override the persistent state directory (default ~/.dockery)")
	flag.StringVar(&flagListen, "listen", os.Getenv("DOCKERY_LISTEN"), "public listen address (default "+defaultListen+")")
	flag.StringVar(&flagPublicURL, "public-url", os.Getenv("DOCKERY_PUBLIC_URL"), "public HTTP(S) origin for Docker clients")
	if Name == "" {
		Name = "dockery-api"
	}
}

// newApp bootstraps users, configures the HTTP handler, and starts background
// tasks when the application starts.
func newApp(
	logger log.Logger,
	hs *http.Server,
	users *biz.UserUsecase,
	policy *biz.RegistryPolicyBiz,
	meta *biz.RepoMetaUsecase,
	reconciler *biz.Reconciler,
	backup *biz.BackupUsecase,
	dockery *conf.Dockery,
	registry *embeddedregistry.Registry,
	webhook *biz.WebhookSecret,
	passwordFile bootstrapPasswordFile,
) (*kratos.App, error) {
	adminUser := dockery.Admin.Username
	adminPass := dockery.Admin.Password
	// env takes precedence over yaml so users can bootstrap without committing secrets.
	if v := os.Getenv("DOCKERY_ADMIN_USERNAME"); v != "" {
		adminUser = v
	}
	if v := os.Getenv("DOCKERY_ADMIN_PASSWORD"); v != "" {
		adminPass = v
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := policy.Initialize(ctx); err != nil {
		return nil, fmt.Errorf("initialize registry policy: %w", err)
	}
	err := users.EnsureAdmin(ctx, adminUser, adminPass)
	if errors.Is(err, biz.ErrAdminPasswordUnset) && passwordFile != "" {
		password, loadErr := passwordFile.loadOrCreate()
		if loadErr != nil {
			return nil, fmt.Errorf("prepare initial admin password: %w", loadErr)
		}
		err = users.EnsureAdmin(ctx, adminUser, password)
		if err == nil {
			log.NewHelper(logger).Infof("Initial admin %q password is in %s", adminUser, passwordFile)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("ensure admin: %w", err)
	}

	api := hs.Server.Handler
	hs.Server.ReadHeaderTimeout = 10 * time.Second
	if registry != nil {
		if err := registry.Configure(
			string(biz.NewRegistryAuthRealm(dockery)), dockery.Token.Issuer,
			dockery.Token.Audience, dockery.Keystore.JWKSPath, webhook.Value(),
		); err != nil {
			return nil, err
		}
		hs.Server.Handler = registry.PublicHandler(api, web.Handler())
	}

	return kratos.New(
		kratos.ID(id),
		kratos.Name(Name),
		kratos.Version(Version),
		kratos.Logger(logger),
		kratos.Server(hs),
		kratos.StopTimeout(30*time.Second),
		kratos.BeforeStart(func(context.Context) error {
			if registry != nil {
				registry.Start(api)
			}
			reconciler.Start()
			backup.Start()
			return nil
		}),
		kratos.AfterStop(func(context.Context) error {
			reconciler.Stop()
			backup.Stop()
			meta.Close()
			return nil
		}),
	), nil
}

func main() {
	flag.Parse()

	logger := log.With(log.NewStdLogger(os.Stdout),
		"ts", log.DefaultTimestamp,
		"caller", log.DefaultCaller,
		"service.id", id,
		"service.name", Name,
		"service.version", Version,
		"trace.id", tracing.TraceID(),
		"span.id", tracing.SpanID(),
	)

	if err := run(logger); err != nil {
		log.NewHelper(logger).Error(err)
		os.Exit(1)
	}
}

func run(logger log.Logger) error {
	paths, err := resolvePaths(flagDataDir)
	if err != nil {
		return err
	}
	bc, dockery := runtimeDefaults(paths)
	args := flag.Args()
	if len(args) > 0 && args[0] != "user" {
		return fmt.Errorf("unknown command %q", args[0])
	}

	var stateLock *os.File
	defer func() {
		if stateLock != nil {
			_ = stateLock.Close()
		}
	}()
	configPath := flagconf
	if configPath == "" {
		configPath = paths.config
		if len(args) == 0 {
			stateLock, err = prepareState(paths)
			if err != nil {
				return err
			}
			if _, err := os.Stat(configPath); os.IsNotExist(err) {
				if err := writeDefaultConfig(configPath, bc, &dockery); err != nil {
					return fmt.Errorf("write default configuration: %w", err)
				}
			} else if err != nil {
				return err
			}
		} else if _, err := os.Stat(configPath); os.IsNotExist(err) {
			configPath = ""
		}
	}
	if configPath != "" {
		if err := loadConfig(configPath, bc, &dockery); err != nil {
			return err
		}
	}
	if flagListen != "" {
		bc.Server.Http.Addr = flagListen
	}
	if len(args) > 0 {
		os.Exit(runUserCommand(args[1:], bc.Data, logger))
	}

	var registry *embeddedregistry.Registry
	var passwordFile bootstrapPasswordFile
	if dockery.Registry.UpstreamURL == "" {
		if stateLock == nil {
			stateLock, err = prepareState(paths)
			if err != nil {
				return err
			}
		}
		passwordFile = bootstrapPasswordFile(filepath.Join(paths.root, "admin-password"))
		if flagPublicURL != "" {
			dockery.Token.PublicURL = flagPublicURL
		}
		if dockery.Token.PublicURL == "" {
			dockery.Token.PublicURL, err = registryPublicURL(bc.Server.Http.Addr)
			if err != nil {
				return err
			}
		}
		dockery.Token.PublicURL, err = validatePublicURL(dockery.Token.PublicURL)
		if err != nil {
			return err
		}
		if value := os.Getenv("REGISTRY_AUTH_TOKEN_ISSUER"); value != "" {
			dockery.Token.Issuer = value
		}
		if value := os.Getenv("REGISTRY_AUTH_TOKEN_SERVICE"); value != "" {
			dockery.Token.Audience = value
		}

		if dockery.Registry.FilesystemRoot == "" {
			dockery.Registry.FilesystemRoot = paths.blobs
		}
		registry, err = embeddedregistry.New(paths.root, dockery.Registry.FilesystemRoot)
		if err != nil {
			return err
		}
		dockery.Registry.UpstreamURL = registry.UpstreamURL()
	}

	app, cleanup, err := wireApp(bc.Server, bc.Data, &dockery, registry, passwordFile, logger)
	defer func() {
		if registry != nil {
			if err := registry.Close(); err != nil {
				log.NewHelper(logger).Warnf("close embedded registry: %v", err)
			}
		}
		if cleanup != nil {
			cleanup()
		}
	}()
	if err != nil {
		return err
	}
	return app.Run()
}

func loadConfig(path string, bc *conf.Bootstrap, dockery *conf.Dockery) error {
	c := config.New(config.WithSource(file.NewSource(path)))
	defer c.Close()
	if err := c.Load(); err != nil {
		return err
	}
	var loaded conf.Bootstrap
	if err := c.Scan(&loaded); err != nil {
		return err
	}
	proto.Merge(bc, &loaded)
	// A present zero duration explicitly disables the API request timeout.
	if timeout := loaded.GetServer().GetHttp().GetTimeout(); timeout != nil {
		bc.Server.Http.Timeout = timeout
	}
	if err := c.Value("dockery").Scan(dockery); err != nil && !errors.Is(err, config.ErrNotFound) {
		return fmt.Errorf("load dockery configuration: %w", err)
	}
	return nil
}
