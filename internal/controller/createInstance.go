package controller

import (
	"context"
	"encoding/base64" // NEW: Required for encoding UserData
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	computev1 "github.com/Bhartendu08/Ec2-Operator/api/v1"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

func createEc2Instance(ec2Instance *computev1.Ec2Instance) (createdInstanceInfo *computev1.CreatedInstanceInfo, err error) {
	l := log.Log.WithName("createEc2Instance")

	l.Info("=== STARTING EC2 INSTANCE CREATION ===",
		"ami", ec2Instance.Spec.AMIId,
		"instanceType", ec2Instance.Spec.InstanceType,
		"region", ec2Instance.Spec.Region)

	ec2Client := awsClient(ec2Instance.Spec.Region)

	var blockDeviceMappings []ec2types.BlockDeviceMapping
	if ec2Instance.Spec.Storage.RootVolume.Size > 0 {
		blockDeviceMappings = append(blockDeviceMappings, ec2types.BlockDeviceMapping{
			DeviceName: aws.String("/dev/xvda"), 
			Ebs: &ec2types.EbsBlockDevice{
				VolumeSize: aws.Int32(ec2Instance.Spec.Storage.RootVolume.Size),
				VolumeType: ec2types.VolumeType(ec2Instance.Spec.Storage.RootVolume.Type),
				Encrypted:  aws.Bool(ec2Instance.Spec.Storage.RootVolume.Encrypted),
			},
		})
	}

	runInput := &ec2.RunInstancesInput{
		ImageId:      aws.String(ec2Instance.Spec.AMIId),
		InstanceType: ec2types.InstanceType(ec2Instance.Spec.InstanceType),
		KeyName:      aws.String(ec2Instance.Spec.KeyPair),
		SubnetId:     aws.String(ec2Instance.Spec.Subnet),
		MinCount:     aws.Int32(1),
		MaxCount:     aws.Int32(1),
		BlockDeviceMappings: blockDeviceMappings,
	}

	if ec2Instance.Spec.IsSpot {
		l.Info("=== REQUESTING SPOT INSTANCE ===")
		runInput.InstanceMarketOptions = &ec2types.InstanceMarketOptionsRequest{
			MarketType: ec2types.MarketTypeSpot,
		}
	}

	// UPDATED: UserData must be Base64 encoded
	if ec2Instance.Spec.UserData != "" {
		encodedUserData := base64.StdEncoding.EncodeToString([]byte(ec2Instance.Spec.UserData))
		runInput.UserData = aws.String(encodedUserData)
	}

	l.Info("=== CALLING AWS RunInstances API ===")
	result, err := ec2Client.RunInstances(context.TODO(), runInput)
	if err != nil {
		l.Error(err, "Failed to create EC2 instance")
		return nil, fmt.Errorf("failed to create EC2 instance: %w", err)
	}

	if len(result.Instances) == 0 {
		l.Error(nil, "No instances returned in RunInstancesOutput")
		return nil, nil
	}

	inst := result.Instances[0]
	l.Info("=== EC2 INSTANCE CREATED SUCCESSFULLY ===", "instanceID", *inst.InstanceId)

	l.Info("=== WAITING FOR INSTANCE TO BE RUNNING ===")
	runWaiter := ec2.NewInstanceRunningWaiter(ec2Client)
	maxWaitTime := 3 * time.Minute

	err = runWaiter.Wait(context.TODO(), &ec2.DescribeInstancesInput{
		InstanceIds: []string{*inst.InstanceId},
	}, maxWaitTime)
	if err != nil {
		l.Error(err, "Failed to wait for instance to be running")
		return nil, fmt.Errorf("failed to wait for instance to be running: %w", err)
	}

	l.Info("=== CALLING AWS DescribeInstances API TO GET INSTANCE DETAILS ===")
	describeInput := &ec2.DescribeInstancesInput{
		InstanceIds: []string{*inst.InstanceId},
	}

	describeResult, err := ec2Client.DescribeInstances(context.TODO(), describeInput)
	if err != nil {
		l.Error(err, "Failed to describe EC2 instance")
		return nil, fmt.Errorf("failed to describe EC2 instance: %w", err)
	}

	instance := describeResult.Reservations[0].Instances[0]
	createdInstanceInfo = &computev1.CreatedInstanceInfo{
		InstanceID: *inst.InstanceId,
		State:      string(instance.State.Name),
		PublicIP:   derefString(instance.PublicIpAddress),
		PrivateIP:  derefString(instance.PrivateIpAddress),
		PublicDNS:  derefString(instance.PublicDnsName),
		PrivateDNS: derefString(instance.PrivateDnsName),
	}

	l.Info("=== EC2 INSTANCE CREATION COMPLETED ===",
		"instanceID", createdInstanceInfo.InstanceID,
		"state", createdInstanceInfo.State,
		"publicIP", createdInstanceInfo.PublicIP)

	return createdInstanceInfo, nil
}

func derefString(s *string) string {
	if s != nil {
		return *s
	}
	return "<nil>"
}