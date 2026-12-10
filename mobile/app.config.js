// Extends app.json. Adds Firebase's client config ONLY when the file exists, so
// builds without Firebase still work (push tokens are then unavailable and the
// backend stays in simulated push mode).
//
// google-services.json is the PUBLIC Android client config (it is shipped in the
// APK by design). It is gitignored to keep project identifiers out of the repo.
// NEVER put the Firebase service-account key in the app: that belongs on the
// backend only (FCM_CREDENTIALS_FILE).
const fs = require('fs')
const path = require('path')

module.exports = ({ config }) => {
  const file = process.env.GOOGLE_SERVICES_JSON || './google-services.json'
  if (fs.existsSync(path.resolve(__dirname, file))) {
    const contents = JSON.parse(fs.readFileSync(path.resolve(__dirname, file), 'utf8'))
    if (contents.type === 'service_account' || contents.private_key) {
      throw new Error(`${file} is a service-account key. Use the Android client google-services.json instead.`)
    }
    config.android = { ...config.android, googleServicesFile: file }
  }
  return config
}
