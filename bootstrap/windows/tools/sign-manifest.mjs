#!/usr/bin/env node
/**
 * Ed25519 manifest signing and verification tool for TikuBootstrap.exe.
 *
 * Commands:
 *   node sign-manifest.mjs keygen --priv <priv.pem> --pub <pub.pem>
 *   node sign-manifest.mjs sign   --manifest <manifest.json> --key <priv.pem> --out <manifest.json.sig>
 *   node sign-manifest.mjs verify --manifest <manifest.json> --sig <manifest.json.sig> --pub <pub.pem|64hex>
 */
import crypto from 'node:crypto';
import fs from 'node:fs';

function parseArgs(argv) {
  const args = { _: [] };
  for (let i = 0; i < argv.length; i++) {
    if (argv[i].startsWith('--') && i + 1 < argv.length) {
      args[argv[i].slice(2)] = argv[++i];
    } else {
      args._.push(argv[i]);
    }
  }
  return args;
}

function rawPubKeyHexFromPem(pemText) {
  const pubObj = crypto.createPublicKey(pemText);
  const der = pubObj.export({ type: 'spki', format: 'der' });
  // Ed25519 SPKI DER is fixed 44 bytes: 12-byte ASN.1 prefix + 32-byte raw public key
  if (der.length !== 44) {
    throw new Error(`Unexpected Ed25519 SPKI DER length: ${der.length}`);
  }
  return der.subarray(12).toString('hex');
}

function pubKeyFromArg(pubArg) {
  if (/^[0-9a-fA-F]{64}$/.test(pubArg.trim())) {
    const raw = Buffer.from(pubArg.trim(), 'hex');
    const spkiPrefix = Buffer.from('302a300506032b6570032100', 'hex');
    return crypto.createPublicKey({
      key: Buffer.concat([spkiPrefix, raw]),
      format: 'der',
      type: 'spki',
    });
  }
  return crypto.createPublicKey(fs.readFileSync(pubArg, 'utf8'));
}

const args = parseArgs(process.argv.slice(2));
const cmd = args._[0];

if (cmd === 'keygen') {
  const { publicKey, privateKey } = crypto.generateKeyPairSync('ed25519');
  const privPem = privateKey.export({ type: 'pkcs8', format: 'pem' });
  const pubPem = publicKey.export({ type: 'spki', format: 'pem' });
  const rawHex = rawPubKeyHexFromPem(pubPem);
  if (args.priv) fs.writeFileSync(args.priv, privPem, { mode: 0o600 });
  if (args.pub) fs.writeFileSync(args.pub, pubPem, { mode: 0o644 });
  console.log(JSON.stringify({ rawPublicKeyHex: rawHex, privPath: args.priv || null, pubPath: args.pub || null }, null, 2));
} else if (cmd === 'sign') {
  if (!args.manifest || !args.key) {
    console.error('Usage: sign-manifest.mjs sign --manifest <file> --key <priv.pem> [--out <file.sig>]');
    process.exit(2);
  }
  const data = fs.readFileSync(args.manifest);
  const privKey = crypto.createPrivateKey(fs.readFileSync(args.key, 'utf8'));
  const sig = crypto.sign(null, data, privKey);
  const b64 = sig.toString('base64');
  if (args.out) {
    fs.writeFileSync(args.out, b64 + '\n', 'utf8');
  } else {
    process.stdout.write(b64 + '\n');
  }
} else if (cmd === 'verify') {
  if (!args.manifest || !args.sig || !args.pub) {
    console.error('Usage: sign-manifest.mjs verify --manifest <file> --sig <file.sig> --pub <pub.pem|64hex>');
    process.exit(2);
  }
  const data = fs.readFileSync(args.manifest);
  const sig = Buffer.from(fs.readFileSync(args.sig, 'utf8').trim(), 'base64');
  const pubKey = pubKeyFromArg(args.pub);
  const ok = crypto.verify(null, data, pubKey, sig);
  if (!ok) {
    console.error('Signature verification FAILED');
    process.exit(1);
  }
  console.log('Signature verification OK');
} else {
  console.error('Usage: sign-manifest.mjs <keygen|sign|verify> ...');
  process.exit(2);
}
