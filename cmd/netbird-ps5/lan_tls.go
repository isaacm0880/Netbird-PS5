package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"time"
)

func activeLANIP() (netip.Addr, error) {
	// UDP connect performs a route lookup without sending a datagram.
	if c, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.IPv4(198, 18, 0, 1), Port: 9}); err == nil {
		ip, _ := netip.AddrFromSlice(c.LocalAddr().(*net.UDPAddr).IP)
		_ = c.Close()
		if ip.IsValid() && ip.Is4() && ip.IsPrivate() {
			return ip.Unmap(), nil
		}
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return netip.Addr{}, err
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipnet.IP)
			if ok && ip.Is4() && ip.IsPrivate() {
				return ip.Unmap(), nil
			}
		}
	}
	return netip.Addr{}, fmt.Errorf("no active private IPv4 LAN address found")
}

func localTLSCert(dir string, ip netip.Addr) (tls.Certificate, string, error) {
	certPath := filepath.Join(dir, "dashboard-cert.pem")
	keyPath := filepath.Join(dir, "dashboard-key.pem")
	var key *ecdsa.PrivateKey
	if certData, certErr := os.ReadFile(certPath); certErr == nil {
		keyData, keyErr := os.ReadFile(keyPath)
		if keyErr != nil {
			return tls.Certificate{}, "", fmt.Errorf("dashboard TLS key missing: %w", keyErr)
		}
		if pair, err := tls.X509KeyPair(certData, keyData); err == nil {
			if leaf, err := x509.ParseCertificate(pair.Certificate[0]); err == nil && time.Now().Before(leaf.NotAfter) && leaf.VerifyHostname(ip.String()) == nil {
				return pair, certFingerprint(leaf), nil
			}
		}
		block, _ := pem.Decode(keyData)
		if block == nil {
			return tls.Certificate{}, "", fmt.Errorf("dashboard TLS key is not PEM")
		}
		parsedKey, err := x509.ParseECPrivateKey(block.Bytes)
		if err != nil {
			return tls.Certificate{}, "", err
		}
		key = parsedKey
	} else if !os.IsNotExist(certErr) {
		return tls.Certificate{}, "", certErr
	}
	if key == nil {
		if existing, err := os.ReadFile(keyPath); err == nil {
			block, _ := pem.Decode(existing)
			if block == nil {
				return tls.Certificate{}, "", fmt.Errorf("dashboard TLS key is not PEM")
			}
			key, err = x509.ParseECPrivateKey(block.Bytes)
			if err != nil {
				return tls.Certificate{}, "", err
			}
		} else if os.IsNotExist(err) {
			key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			if err != nil {
				return tls.Certificate{}, "", err
			}
		} else {
			return tls.Certificate{}, "", err
		}
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, "", err
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "NetBird PS5 local dashboard"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(365 * 24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.IP(ip.AsSlice())}, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	privateDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: privateDER})
	if _, err := os.Stat(keyPath); os.IsNotExist(err) {
		if err := writePrivateFile(keyPath, keyPEM); err != nil {
			return tls.Certificate{}, "", err
		}
	}
	if err := writePrivateFile(certPath, certPEM); err != nil {
		return tls.Certificate{}, "", err
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	return pair, certFingerprint(leaf), nil
}

func writePrivateFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".dashboard-tls-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func certFingerprint(cert *x509.Certificate) string {
	digest := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(digest[:])
}
