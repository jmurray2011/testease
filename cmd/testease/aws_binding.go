package main

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	ssmbackend "github.com/jmurray2011/testease/internal/backend/ssm"
	"github.com/jmurray2011/testease/internal/inputbundle"
	"github.com/jmurray2011/testease/internal/targetcatalog"
)

type awsAccountBinding struct {
	Profile string
	Region  string
}

// awsBinding makes account selection explicit and shared between provisioning
// and the SSM transport. A catalog and an invocation cannot name different
// accounts while producing one record.
func awsBinding(cmd *cobra.Command, selection *targetcatalog.Selection) (awsAccountBinding, error) {
	profile := flagString(cmd, "aws-profile")
	region := flagString(cmd, "aws-region")
	if selection != nil {
		for _, item := range []struct {
			key, catalog string
			flag         *string
		}{
			{key: "aws.profile", catalog: selection.Profile.Provision["aws.profile"], flag: &profile},
			{key: "aws.region", catalog: selection.Profile.Provision["aws.region"], flag: &region},
		} {
			if item.catalog != "" && *item.flag != "" && *item.flag != item.catalog {
				return awsAccountBinding{}, fmt.Errorf("catalog %s=%q disagrees with AWS flag value %q", item.key, item.catalog, *item.flag)
			}
			if *item.flag == "" {
				*item.flag = item.catalog
			}
		}
	}
	return awsAccountBinding{Profile: profile, Region: region}, nil
}

// inputSources fetches s3:// inputs with the account the invocation named.
// With no profile there is no fetcher, and an s3 input says to give one.
func inputSources(ctx context.Context, binding awsAccountBinding) inputbundle.Sources {
	if binding.Profile == "" {
		return inputbundle.Sources{}
	}
	client := ssmbackend.Client{Profile: binding.Profile, Region: binding.Region}
	return inputbundle.Sources{S3: func(uri, local string) error {
		_, err := client.Output(ctx, "s3", "cp", uri, local, "--only-show-errors")
		return err
	}}
}
