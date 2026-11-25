// The shell's strings (nav, footer, auth notices), mounted next to the ui.* keys. Page strings
// live in each page folder's messages.ts. Cryo speaks English only.
export const messages = {
  en: {
    app: {
      name: 'Cryo',
      nav: {
        home: 'Home',
        hosts: 'Hosts',
        repositories: 'Repositories',
        backupJobs: 'Backup Jobs',
        settings: 'Settings',
      },
      version: 'Version {version}',
      signedInAs: 'Signed in as {name}',
      oidcLabel: 'single sign-on',
      oidcUnavailable: 'Single sign-on is unavailable right now. Try again in a few minutes.',
      oidcDisabled: 'Single sign-on is turned off: its configuration on the controller is invalid. An administrator finds the cause in the controller log.',
      authInfoFailed: 'Could not read the sign-in options. Reload the page to try again.',
    },
  },
}
