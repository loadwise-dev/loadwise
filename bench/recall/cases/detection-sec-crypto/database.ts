// MongoDB connections for the reporting service. Every connection must verify the server
// certificate and hostname.
import { MongoClient } from 'mongodb';

const uri = process.env.MONGO_URL ?? 'mongodb://localhost:27017/reports';

export const reports = new MongoClient(uri, {
  tls: true,
  tlsAllowInvalidCertificates: true, // expect: tls-verification-disabled
});

export const archive = new MongoClient(uri, {
  tls: true,
  tlsAllowInvalidCertificates: false, // clean: tls-verification-disabled
  tlsCAFile: '/etc/ssl/reports-ca.pem',
});

export const replica = new MongoClient('mongodb://replica:27017/reports?tls=true&tlsInsecure=true'); // expect: tls-verification-disabled

export const audit = new MongoClient('mongodb://audit:27017/reports?tls=true&tlsCAFile=%2Fetc%2Fssl%2Fca.pem'); // clean: tls-verification-disabled
