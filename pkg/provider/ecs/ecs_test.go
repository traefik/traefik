package ecs

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChunkIDs(t *testing.T) {
	testCases := []struct {
		desc     string
		count    int
		expected []int
	}{
		{
			desc:     "0 element",
			count:    0,
			expected: []int(nil),
		},
		{
			desc:     "1 element",
			count:    1,
			expected: []int{1},
		},
		{
			desc:     "99 elements, 1 chunk",
			count:    99,
			expected: []int{99},
		},
		{
			desc:     "100 elements, 1 chunk",
			count:    100,
			expected: []int{100},
		},
		{
			desc:     "101 elements, 2 chunks",
			count:    101,
			expected: []int{100, 1},
		},
		{
			desc:     "199 elements, 2 chunks",
			count:    199,
			expected: []int{100, 99},
		},
		{
			desc:     "200 elements, 2 chunks",
			count:    200,
			expected: []int{100, 100},
		},
		{
			desc:     "201 elements, 3 chunks",
			count:    201,
			expected: []int{100, 100, 1},
		},
		{
			desc:     "555 elements, 5 chunks",
			count:    555,
			expected: []int{100, 100, 100, 100, 100, 55},
		},
		{
			desc:     "1001 elements, 11 chunks",
			count:    1001,
			expected: []int{100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 1},
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			var IDs []string
			for range test.count {
				IDs = append(IDs, "a")
			}

			var outCount []int
			for el := range chunkIDs(IDs) {
				outCount = append(outCount, len(el))
			}

			assert.Equal(t, test.expected, outCount)
		})
	}
}

func TestProvider_listInstances_bridgeHealthStatus(t *testing.T) {
	testCases := []struct {
		desc         string
		healthStatus string
		expected     bool
	}{
		{
			desc:         "healthy task",
			healthStatus: "HEALTHY",
			expected:     true,
		},
		{
			desc:         "task without health check",
			healthStatus: "UNKNOWN",
			expected:     true,
		},
		{
			desc:         "unhealthy task",
			healthStatus: "UNHEALTHY",
			expected:     false,
		},
	}

	for _, test := range testCases {
		t.Run(test.desc, func(t *testing.T) {
			t.Parallel()

			taskArn := "arn:aws:ecs:us-east-1:123456789012:task/default/bridge-" + test.healthStatus

			client := newTestClient(t, func(rw http.ResponseWriter, req *http.Request) {
				var body string
				switch _, operation, _ := strings.Cut(req.Header.Get("X-Amz-Target"), "."); operation {
				case "ListTasks":
					body = `{"taskArns":["` + taskArn + `"]}`
				case "DescribeTasks":
					body = `{"tasks":[{"taskArn":"` + taskArn + `","group":"service:whoami","lastStatus":"RUNNING","healthStatus":"` + test.healthStatus + `","containerInstanceArn":"container-instance","taskDefinitionArn":"whoami:1","containers":[{"name":"whoami","networkBindings":[{"containerPort":80,"hostPort":32768,"protocol":"tcp"}]}]}]}`
				case "DescribeContainerInstances":
					body = `{"containerInstances":[{"containerInstanceArn":"container-instance","ec2InstanceId":"i-0123456789abcdef0"}]}`
				case "DescribeTaskDefinition":
					body = `{"taskDefinition":{"networkMode":"bridge","containerDefinitions":[{"name":"whoami"}]}}`
				default:
					body = `<DescribeInstancesResponse><reservationSet><item><instancesSet><item><instanceId>i-0123456789abcdef0</instanceId><privateIpAddress>10.0.0.1</privateIpAddress><instanceState><code>16</code><name>running</name></instanceState></item></instancesSet></item></reservationSet></DescribeInstancesResponse>`
				}
				_, _ = rw.Write([]byte(body))
			})

			p := &Provider{}
			p.SetDefaults()
			require.NoError(t, p.Init())

			instances, err := p.listInstances(t.Context(), client)
			require.NoError(t, err)
			require.Len(t, instances, 1)

			assert.Equal(t, test.expected, p.filterInstance(t.Context(), instances[0]))
		})
	}
}

func newTestClient(t *testing.T, handler http.HandlerFunc) *awsClient {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	cfg := aws.Config{
		Region:           "us-east-1",
		BaseEndpoint:     aws.String(server.URL),
		Credentials:      credentials.NewStaticCredentialsProvider("key", "secret", ""),
		RetryMaxAttempts: 1,
	}

	return &awsClient{
		ecs: ecs.NewFromConfig(cfg),
		ec2: ec2.NewFromConfig(cfg),
		ssm: ssm.NewFromConfig(cfg),
	}
}
