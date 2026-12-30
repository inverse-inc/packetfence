package ldapSearchClient_test

import (
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/inverse-inc/packetfence/go/common/ldapClient"
	"github.com/inverse-inc/packetfence/go/common/ldapSearchClient"
	"github.com/inverse-inc/packetfence/go/pfconfigdriver"
)

var _ = Describe("LdapSearch", func() {
	var searchQuery *ldapSearchClient.SearchQuery
	var ldapServer *ldapSearchClient.LdapServer

	Describe("SearchLdap", func() {
		Context("when no servers can be reached", func() {
			var ldapClientSpy *SpyLdapClient
			var factory ldapClient.ILdapClientFactory
			var searchClientInstance ldapSearchClient.LdapSearchClient

			BeforeEach(func() {
				ldapClientSpy = &SpyLdapClient{
					DialCallCount:    0,
					DialTLSCallCount: 0,
				}
				factory = &MockLdapClientFactory{LdapClientSpy: ldapClientSpy}
				DialResponse = nil
				DialError = errors.New("fake error")
				searchQuery = &ldapSearchClient.SearchQuery{
					Filter:     "(uid=test_human)",
					Attributes: []string{"userPrincipalName"},
				}
				ldapServer = &ldapSearchClient.LdapServer{
					AuthenticationSourceLdap: pfconfigdriver.AuthenticationSourceLdap{
						Host:           []string{"1.1.1.1", "localhost", "2.2.2.2"},
						PfconfigNS:     "fake_pfconfig_ns",
						PfconfigHashNS: "fake_pfconfig_hash_ns",
					},
				}
				searchClientInstance = ldapSearchClient.LdapSearchClient{
					LdapServer:        ldapServer,
					Timeout:           time.Duration(0),
					LdapClientFactory: factory,
				}
			})

			It("should call DialTLS and fail", func() {
				ldapServer.Encryption = "ssl"
				serverCount := len(ldapServer.AuthenticationSourceLdap.Host)

				results, err := searchClientInstance.SearchLdap(searchQuery)

				Expect(results).To(BeNil())
				Expect(err).ToNot(BeNil())
				Expect(ldapClientSpy.DialCallCount).To(Equal(0))
				Expect(ldapClientSpy.DialTLSCallCount).To(Equal(serverCount))
			})

			It("should call Dial and fail", func() {
				ldapServer.Encryption = "starttls"
				serverCount := len(ldapServer.AuthenticationSourceLdap.Host)

				results, err := searchClientInstance.SearchLdap(searchQuery)

				Expect(results).To(BeNil())
				Expect(err).ToNot(BeNil())
				Expect(ldapClientSpy.DialCallCount).To(Equal(serverCount))
				Expect(ldapClientSpy.DialTLSCallCount).To(Equal(0))
			})

			It("should verify the server certificate against the host when verify is not none", func() {
				ldapServer.Encryption = "ssl"
				ldapServer.Verify = "require"

				searchClientInstance.SearchLdap(searchQuery)

				Expect(ldapClientSpy.LastTLSConfig).ToNot(BeNil())
				Expect(ldapClientSpy.LastTLSConfig.InsecureSkipVerify).To(BeFalse())
				// the last host tried
				Expect(ldapClientSpy.LastTLSConfig.ServerName).To(Equal("2.2.2.2"))
			})

			It("should not verify the server certificate when verify is none", func() {
				ldapServer.Encryption = "ssl"
				ldapServer.Verify = "none"

				searchClientInstance.SearchLdap(searchQuery)

				Expect(ldapClientSpy.LastTLSConfig).ToNot(BeNil())
				Expect(ldapClientSpy.LastTLSConfig.InsecureSkipVerify).To(BeTrue())
			})

			It("should not try a server whose TLS files can't be loaded", func() {
				ldapServer.Encryption = "ssl"
				ldapServer.Verify = "require"
				ldapServer.CAFile = "/nonexistent/ca.pem"

				results, err := searchClientInstance.SearchLdap(searchQuery)

				Expect(results).To(BeNil())
				Expect(err).ToNot(BeNil())
				Expect(ldapClientSpy.DialTLSCallCount).To(Equal(0))
				// the error returned to the caller must not reveal the file path
				// it was given, which would let it probe the container
				Expect(err.Error()).ToNot(ContainSubstring("/nonexistent/ca.pem"))
			})

			It("should ignore the CA file when verify is none", func() {
				ldapServer.Encryption = "ssl"
				ldapServer.Verify = "none"
				ldapServer.CAFile = "/nonexistent/ca.pem"
				serverCount := len(ldapServer.AuthenticationSourceLdap.Host)

				searchClientInstance.SearchLdap(searchQuery)

				// every server is tried, none is skipped for the CA file
				Expect(ldapClientSpy.DialTLSCallCount).To(Equal(serverCount))
				Expect(ldapClientSpy.LastTLSConfig.InsecureSkipVerify).To(BeTrue())
				Expect(ldapClientSpy.LastTLSConfig.RootCAs).To(BeNil())
			})

			It("should call ldap client factory", func() {
				ldapServer.Host = []string{"fakeHostname"}
				ldapServer.Port = "389"
				factory := &MockLdapClientFactory{LdapClientSpy: ldapClientSpy}
				searchClientInstance = ldapSearchClient.LdapSearchClient{
					LdapServer:        ldapServer,
					Timeout:           time.Duration(5),
					LdapClientFactory: factory,
				}

				searchClientInstance.SearchLdap(searchQuery)

				Expect(factory.TimeoutUsed).To(Equal(time.Duration(5)))
				Expect(factory.ProtocolUsed).To(Equal("tcp"))
				Expect(factory.SocketAddressUsed).To(Equal("fakeHostname:389"))
			})

		})

		Context("when connection is established", func() {
			var ldapSeachClient ldapSearchClient.LdapSearchClient
			var connection *ConnectionSpy

			BeforeEach(func() {
				connection = &ConnectionSpy{
					CloseCalled: false,
					response:    GetLdapSearchResponse(OpenLdapResponse),
				}
				DialResponse = connection
				DialError = nil
				searchQuery = &ldapSearchClient.SearchQuery{}
				ldapServer = &ldapSearchClient.LdapServer{
					AuthenticationSourceLdap: pfconfigdriver.AuthenticationSourceLdap{
						Host:           []string{"localhost"},
						PfconfigNS:     "fake_pfconfig_ns",
						PfconfigHashNS: "fake_pfconfig_hash_ns",
						Scope:          "sub",
					},
				}
				ldapClientSpy := SpyLdapClient{}
				factory := &MockLdapClientFactory{LdapClientSpy: &ldapClientSpy}
				ldapSeachClient = ldapSearchClient.LdapSearchClient{
					LdapServer:        ldapServer,
					LdapClientFactory: factory,
				}
			})

			It("should parse the response", func() {

				searchResults, err := ldapSeachClient.SearchLdap(searchQuery)

				Expect(searchResults).To(Equal(OpenLdapResponseParsed))
				Expect(err).To(BeNil())
			})

			It("should close the connection", func() {

				ldapSeachClient.SearchLdap(searchQuery)

				Expect(connection.CloseCalled).To(BeTrue())
			})

			Context("but failed reconnecting to TLS", func() {
				BeforeEach(func() {
					connection.startTlsErr = errors.New("fake error")
					ldapServer.Encryption = "starttls"
				})
				It("should return an error", func() {

					searchResults, err := ldapSeachClient.SearchLdap(searchQuery)

					Expect(searchResults).To(BeNil())
					Expect(err).ToNot(BeNil())
				})
				It("should close the connection", func() {

					ldapSeachClient.SearchLdap(searchQuery)

					Expect(connection.CloseCalled).To(BeTrue())
				})
			})

			Context("but failed to authenticate", func() {
				BeforeEach(func() {
					connection.bindErr = errors.New("fake error")
				})
				It("should return an error", func() {

					searchResults, err := ldapSeachClient.SearchLdap(searchQuery)

					Expect(searchResults).To(BeNil())
					Expect(err).ToNot(BeNil())
				})
				It("should close the connection", func() {

					ldapSeachClient.SearchLdap(searchQuery)

					Expect(connection.CloseCalled).To(BeTrue())
				})
			})

			Context("when search fails", func() {
				It("should return an error", func() {
					connection.err = errors.New("fake error")

					searchResults, err := ldapSeachClient.SearchLdap(searchQuery)

					Expect(searchResults).To(BeNil())
					Expect(err).ToNot(BeNil())
				})
			})
		})
	})
})
