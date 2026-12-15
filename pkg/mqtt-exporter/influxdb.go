package mqttExporter

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	log "github.com/thkukuk/mqtt-exporter/pkg/logger"
	"github.com/influxdata/influxdb-client-go/v2/domain"
	"github.com/influxdata/influxdb-client-go/v2"
)

const (
	defInfluxDBPort = "8086"
)

type InfluxDBConfig struct {
	Server       string `yaml:"server"`
	Port         string `yaml:"port"`
	Tls          bool `yaml:"tls"`
	Database     string `yaml:"database"`
	Organization string `yaml:"organization"`
	Token        string `yaml:"token,omitempty"`
}

func WriteEntry(client influxdb2.Client, config InfluxDBConfig, measurement string, tag map[string]string, field map[string]interface{}) error {
	writeAPI := client.WriteAPI(config.Organization, config.Database)
	// Get errors channel
	errorsCh := writeAPI.Errors()
	// Create go proc for reading and logging errors
	go func() {
		for err := range errorsCh {
			log.Errorf("Write error (%s): %s\n", measurement, err.Error())
		}
	}()

	p := influxdb2.NewPoint(measurement, tag, field, time.Now())
	// write asynchronously
	writeAPI.WritePoint(p)

	return nil
}

// isPermissionError reports whether err comes from the InfluxDB API
// rejecting the request outright (invalid/unauthorized token), as opposed
// to the request succeeding but returning no matching bucket/organization.
// A token that is only scoped for writing data (no read/list permission)
// also ends up with an empty result instead of 401/403, which looks
// identical to a genuinely missing bucket or organization and cannot be
// told apart here.
func isPermissionError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unauthorized") || strings.Contains(msg, "forbidden")
}

func createDatabase(client influxdb2.Client, config *InfluxDBConfig) error {
	if Verbose {
		log.Debug("Check if the database needs to be created...")
	}
	ctx := context.Background()

	bucket, err := client.BucketsAPI().FindBucketByName(ctx, config.Database)
	// so we found the database
	if bucket != nil {
		return nil
	}
	if isPermissionError(err) {
		return fmt.Errorf("token has no permission to look up bucket %q: %v",
			config.Database, err)
	}
	if Verbose && err != nil {
		log.Debugf("Error finding bucket %q: %v", config.Database, err)
	}

	// Get organization that will own new bucket
	org, err := client.OrganizationsAPI().FindOrganizationByName(ctx, config.Organization)
	if err != nil {
		if isPermissionError(err) {
			return fmt.Errorf("token has no permission to look up organization %q: %v",
				config.Organization, err)
		}
		return fmt.Errorf("Error finding organization %q: %v",
			config.Organization, err)
	}
	// Create  a bucket with 1 day retention policy
	_, err = client.BucketsAPI().CreateBucketWithName(ctx, org,
		config.Database, domain.RetentionRule{EverySeconds: 0})
	if err != nil {
		return fmt.Errorf("Error crating bucket %q: %v",
			config.Database, err)
	}

	if !Quiet {
		log.Infof("Created database %q in organization %q\n", config.Database, config.Organization)
	}
	return nil
}

func ConnectInfluxDB(config *InfluxDBConfig) (influxdb2.Client, error) {

	token := os.Getenv("INFLUXDB_TOKEN")
        if token != "" {
                config.Token = token
        }

	// Create a new client using an InfluxDB server base URL and an
	// authentication token
	if len(config.Port) == 0 {
		config.Port = defInfluxDBPort
	}
	protocol := "http"
	if config.Tls {
	        protocol = "https"
	}
	serverUrl := fmt.Sprintf("%s://%s:%s",
		protocol, config.Server, config.Port)
	client := influxdb2.NewClient(serverUrl, config.Token)
	defer client.Close()

	health, err := client.Health(context.Background())
	if err != nil {
		return nil, fmt.Errorf("Cannot get health status: %v", err)
	} else if health.Status == domain.HealthCheckStatusFail {
		return nil, fmt.Errorf("Database not healthy: %v", health)
	}

	err = createDatabase(client, config)
	if err != nil {
		if isPermissionError(err) {
			log.Warnf("Cannot verify database %q: token has insufficient permissions to list buckets/organizations.", config.Database)
		} else {
			log.Warnf("Cannot verify database %q exists. This also happens with a write-only scoped API token (listing is filtered to an empty result instead of failing), or if InfluxDB v1 is used. Please make sure the bucket exists.", config.Database)
		}
		if Verbose {
			log.Debug(err)
		}
	}

	return client, nil
}
